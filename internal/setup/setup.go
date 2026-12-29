// Package setup installs the user service and checks that everything the
// phone link needs is in place.
package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"breadway.dev/breadpair/internal/daemon"
	"breadway.dev/breadpair/internal/executil"
	"breadway.dev/breadpair/internal/helper"
	"breadway.dev/breadpair/internal/pairing"
	"breadway.dev/breadpair/internal/panel"
	"breadway.dev/breadpair/internal/state"
	"breadway.dev/breadpair/internal/unlock"
)

const unit = `[Unit]
Description=Bluetooth link to the paired phone
After=breadd.service

[Service]
ExecStart=%h/.local/bin/phone daemon
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
`

const die = `# breadpair root helper
#
# The helper checks every action and argument. sudoers allows only this file.
#
# Install with:
#   sudo install -Dm755 %s /usr/local/libexec/breadpair-helper
#   sudo install -m 440 %s /etc/sudoers.d/breadpair
#   sudo visudo -cf /etc/sudoers.d/breadpair

%s ALL=(root) NOPASSWD: /usr/local/libexec/breadpair-helper
`

var tools = []struct{ name, pkg string }{
	{"wpa_supplicant", "wpa_supplicant"}, {"wpa_cli", "wpa_supplicant"}, {"dnsmasq", "dnsmasq"},
	{"iw", "iw"}, {"ip", "iproute2"}, {"nmcli", "networkmanager"}, {"adb", "android-tools"},
	{"scrcpy", "scrcpy"}, {"secret-tool", "libsecret"}, {"notify-send", "libnotify"},
	{"zenity", "zenity"}, {"bluetoothctl", "bluez-utils"},
}

// Setup puts the binary and user service in place, then pairs and
// prepares the phone if it is on USB.
func Setup(ctx context.Context, adapter string) error {
	var missing []string
	for _, t := range tools {
		if _, err := exec.LookPath(t.name); err != nil {
			missing = append(missing, t.pkg)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("install these first: sudo pacman -S %s", strings.Join(unique(missing), " "))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	userUnit := filepath.Join(home, ".config/systemd/user/breadpair.service")
	if packaged(self, packagedUnits) {
		// The package owns the program and the service. A copy made by an
		// earlier setup would hide every update.
		if raw, err := os.ReadFile(userUnit); err == nil && string(raw) == unit {
			if err := os.Remove(userUnit); err != nil {
				return err
			}
		}
		if old := filepath.Join(home, ".local/bin/phone"); exists(old) {
			fmt.Printf("note  %s hides the installed %s; remove it\n", old, self)
		}
	} else {
		if err := installFile(self, filepath.Join(home, ".local/bin/phone"), 0o755); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(userUnit), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(userUnit, []byte(unit), 0o644); err != nil {
			return err
		}
	}
	if _, err := executil.Run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if _, err := executil.Run(ctx, "systemctl", "--user", "enable", "--now", "breadpair.service"); err != nil {
		return err
	}
	if _, err := executil.Run(ctx, "systemctl", "--user", "restart", "breadpair.service"); err != nil {
		return err
	}
	fmt.Println("installed the background service")

	if err := helper.Check(ctx); err != nil {
		configDir := filepath.Join(home, ".config/breadpair")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			return err
		}
		staged := filepath.Join(configDir, "breadpair-helper")
		if err := installFile(self, staged, 0o755); err != nil {
			return err
		}
		sudoers := filepath.Join(configDir, "sudoers.d-breadpair")
		me, err := user.Current()
		if err != nil {
			return err
		}
		body := renderSudoers(staged, sudoers, me.Username)
		if err := os.WriteFile(sudoers, []byte(body), 0o600); err != nil {
			return err
		}
		fmt.Printf("The root helper is not installed or not allowed yet. Run:\n  sudo install -Dm755 %s %s\n  sudo install -m 440 %s /etc/sudoers.d/breadpair\n  sudo visudo -cf /etc/sudoers.d/breadpair\nThen run 'phone setup' again.\n", staged, helper.Path, sudoers)
		return errors.New("the root helper is not installed")
	}
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	if _, err := pairing.Key(dir); err != nil {
		if _, usbErr := pairing.USB(ctx); usbErr != nil {
			fmt.Println("No phone is paired yet. Plug it in with USB debugging on and unlocked,")
			fmt.Println("allow this computer on the phone, then run 'phone setup' again.")
			return errors.New("the phone is not paired")
		}
		if err := pairing.Pair(ctx, dir, adapter); err != nil {
			return err
		}
		fmt.Println("paired the phone")
	}
	if _, usbErr := pairing.USB(ctx); usbErr == nil {
		if err := pairing.Prepare(ctx); err != nil {
			fmt.Printf("prepared the phone for now, but could not make adb network-ready: %v\n", err)
		} else {
			fmt.Println("ready: adb listens until the phone restarts")
		}
	}
	if !unlock.Saved(ctx) {
		fmt.Println("Optional: run 'phone pin' to have the phone unlock when the panel opens.")
	}
	fmt.Println("done. Bind a key to 'phone toggle' to open and close the phone (see the README).")
	return nil
}

func renderSudoers(staged, sudoers, user string) string {
	return fmt.Sprintf(die, staged, sudoers, user)
}

// Doctor reports what is missing or broken. It changes nothing.
func Doctor(ctx context.Context) error {
	failed := false
	pass := func(ok bool, name, fix string) {
		if ok {
			fmt.Printf("ok    %s\n", name)
		} else {
			failed = true
			fmt.Printf("FAIL  %s\n      %s\n", name, fix)
		}
	}
	for _, t := range tools {
		_, err := exec.LookPath(t.name)
		pass(err == nil, "found "+t.name, "install "+t.pkg)
	}
	if err := helper.Check(ctx); err == nil {
		fmt.Println("ok    root helper installed and allowed without a password")
	} else {
		failed = true
		fmt.Println("FAIL  root helper is not installed or not allowed\n      run 'phone setup' for the sudo install commands")
	}
	enabled, _ := executil.Run(ctx, "systemctl", "--user", "is-enabled", "breadpair.service")
	active, _ := executil.Run(ctx, "systemctl", "--user", "is-active", "breadpair.service")
	pass(enabled.Code == 0, "background service enabled", "run 'phone setup'")
	pass(active.Code == 0, "background service running", "systemctl --user enable --now breadpair.service")
	dir, _ := state.Dir()
	if _, err := pairing.Key(dir); err == nil {
		fmt.Println("ok    phone paired")
	} else {
		pass(false, "phone paired", "plug in over USB and run 'phone pair'")
	}
	if unlock.Saved(ctx) {
		fmt.Println("ok    PIN saved (unlocks on open, locks on close)")
	} else {
		fmt.Println("note  no PIN saved; run 'phone pin' to unlock automatically")
	}
	if s, err := daemon.Ask(daemon.Request{}); err != nil {
		pass(false, "phone daemon answers", "systemctl --user restart breadpair.service")
	} else if s.Connected {
		fmt.Printf("ok    phone connected over Bluetooth, battery %d%%\n", s.Level)
	} else {
		fmt.Println("note  phone daemon is running, but the phone is not connected")
	}
	_, panelErr := os.Stat(panel.Path())
	pass(panelErr == nil, "panel installed", "bakery install breadpair, or run panel/build.sh")
	if self, err := os.Executable(); err == nil && !sameContent(self, helper.Path) {
		fmt.Println("note  the root helper is from another build; 'sudo install -Dm755 " + self + " " + helper.Path + "' updates it")
	}
	if out, err := executil.Output(ctx, "adb", "devices", "-l"); err == nil && strings.Contains(out, " usb:") {
		if _, err := executil.Output(ctx, "adb", "shell", "pm", "path", "dev.breadway.breadpair"); err == nil {
			fmt.Println("ok    companion app installed on the USB phone")
		} else {
			failed = true
			fmt.Println("FAIL  companion app is not installed on the phone\n      cd android && make && adb install -r breadpair-companion.apk")
		}
	}
	if failed {
		return errors.New("something needs attention")
	}
	return nil
}

// Where a package puts the service.
var packagedUnits = []string{"/usr/lib/systemd/user/breadpair.service", "/usr/local/lib/systemd/user/breadpair.service"}

// packaged reports whether a system service already runs this program.
func packaged(self string, units []string) bool {
	for _, path := range units {
		if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), "ExecStart="+self+" daemon\n") {
			return true
		}
	}
	return false
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func sameContent(a, b string) bool {
	x, errA := os.ReadFile(a)
	y, errB := os.ReadFile(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

func unique(all []string) []string {
	var out []string
	for _, s := range all {
		if !contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func contains(all []string, s string) bool {
	for _, a := range all {
		if a == s {
			return true
		}
	}
	return false
}

func installFile(src, dst string, mode os.FileMode) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if target, err := os.Stat(dst); err == nil && os.SameFile(info, target) {
		return nil
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
