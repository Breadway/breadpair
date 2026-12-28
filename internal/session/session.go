// Package session is the orchestration behind `phone up`, `down`, and `status`.
package session

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"breadway.dev/breadpair/internal/bread"
	"breadway.dev/breadpair/internal/daemon"
	"breadway.dev/breadpair/internal/executil"
	"breadway.dev/breadpair/internal/nm"
	"breadway.dev/breadpair/internal/pairing"
	"breadway.dev/breadpair/internal/state"
	"breadway.dev/breadpair/internal/statuswin"
	"breadway.dev/breadpair/internal/unlock"
	"breadway.dev/breadpair/internal/wifi"
)

// Options are the flags of `phone up`.
type Options struct {
	Iface       string
	StationSSID string
	LinkTimeout time.Duration
	JoinTimeout time.Duration
	ADBTimeout  time.Duration
	NoScrcpy    bool
}

func DefaultOptions() Options {
	return Options{
		Iface:       "wlan0",
		LinkTimeout: 30 * time.Second,
		JoinTimeout: 45 * time.Second,
		ADBTimeout:  15 * time.Second,
	}
}

// Up runs the whole path. A live session is reported and left alone. A failure
// after the group is up tears it down again.
func Up(ctx context.Context, opt Options) (err error) {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	var sw *statuswin.Window
	if existing, err := state.Load(dir); err == nil {
		if alive(existing) {
			if opt.NoScrcpy || running(existing.ScrcpyPID) == "running" || existing.ADBSerial == "" {
				fmt.Printf("already up: group %s on %s\n", existing.SSID, existing.GroupIface)
				return nil
			}
			sw = statuswin.Start("Opening the phone screen...")
			defer func() {
				if err != nil {
					sw.Fail(err)
				} else {
					sw.Close()
				}
			}()
			return mirror(dir, existing, sw)
		}
		if err := Down(ctx, opt.Iface); err != nil {
			return err
		}
	}
	for _, tool := range []string{"nmcli", "iw", "ip", "adb", "scrcpy"} {
		if err := executil.Look(tool); err != nil {
			return err
		}
	}
	sw = statuswin.Start("Finding your phone...")
	defer func() {
		if err != nil {
			sw.Fail(err)
		} else {
			sw.Close()
		}
	}()

	if err := daemon.WaitConnected(ctx, opt.LinkTimeout); err != nil {
		return err
	}
	sw.Update("Phone found over Bluetooth. Starting the direct link...")
	fmt.Println("phone found over Bluetooth")

	route, _ := nm.DefaultRouteDev(ctx)
	ws, err := wifi.Up(ctx, wifi.Config{
		StateDir:        dir,
		StationIface:    opt.Iface,
		StationSSID:     opt.StationSSID,
		HadDefaultRoute: route != "" && route != opt.Iface,
	})
	if err != nil {
		return fmt.Errorf("wifi: %w", err)
	}
	st := toState(ws)
	if err := state.Save(dir, st); err != nil {
		_ = wifi.Down(context.Background(), ws)
		return err
	}
	defer func() {
		if err != nil {
			_ = Down(context.Background(), opt.Iface)
		}
	}()
	fmt.Printf("direct link %s on %d MHz\n", ws.Group.SSID, ws.Group.Frequency)
	sw.Update("Direct link ready. Waiting for the phone to join...")

	// Bluetooth can blink while the radio changes channel.
	if err := daemon.WaitConnected(ctx, opt.LinkTimeout); err != nil {
		return err
	}
	join := daemon.Message{T: "join", SSID: ws.Group.SSID, Passphrase: ws.Group.Passphrase}
	if _, err := daemon.Ask(daemon.Request{Message: &join}); err != nil {
		return err
	}
	sw.Update("Waiting for the phone to join the direct link...")
	ip, _, err := wifi.WaitForLease(ctx, dir, ws.Group.Iface, opt.JoinTimeout)
	if err != nil {
		return err
	}
	if !wifi.GroupNet().Contains(ip) {
		return fmt.Errorf("lease %s is outside the group subnet", ip)
	}
	fmt.Printf("phone joined at %s\n", ip)
	st.PhoneIP = ip.String()

	sw.Update("Phone joined. Connecting control...")
	serial := net.JoinHostPort(st.PhoneIP, pairing.ADBPort)
	if err := adbConnect(ctx, serial, opt.ADBTimeout); err != nil {
		return fmt.Errorf("%w\nphone: after a phone restart, plug it in and run 'phone prepare'", err)
	}
	st.ADBSerial = serial
	if err := state.Save(dir, st); err != nil {
		return err
	}
	if opt.NoScrcpy {
		return nil
	}
	return mirror(dir, st, sw)
}

func mirror(dir string, st state.Session, sw *statuswin.Window) error {
	// Unlock before scrcpy starts. scrcpy with --turn-screen-off exits as
	// soon as the phone is woken and unlocked, so a phone with a saved PIN
	// keeps its screen on instead, held awake while the window is open.
	sw.Update("Unlocking your phone...")
	uctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	unlocked, err := unlock.Phone(uctx, st.ADBSerial)
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "phone: %v\n", err)
		_ = exec.Command("notify-send", "--app-name=Phone", "Phone", err.Error()).Run()
	}
	if unlocked {
		st.Unlocked = true
		if err := state.Save(dir, st); err != nil {
			return err
		}
	}
	sw.Update("Opening the phone screen...")
	// Let the status window go before scrcpy's window appears in the same strip.
	sw.Close()
	pid, err := startScrcpy(dir, st.ADBSerial, unlock.Saved(context.Background()))
	if err != nil {
		return fmt.Errorf("scrcpy: %w", err)
	}
	st.ScrcpyPID = pid
	if err := state.Save(dir, st); err != nil {
		return err
	}
	if err := watch(pid); err != nil {
		return err
	}
	bread.Emit("control.started", struct{}{})
	fmt.Println("scrcpy is running")
	return nil
}

// watch starts a process that ends the session when the window closes, so that
// Wi-Fi never stays taken.
func watch(pid int) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "watch", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Live reports whether a session is up.
func Live() bool {
	dir, err := state.Dir()
	if err != nil {
		return false
	}
	st, err := state.Load(dir)
	return err == nil && alive(st)
}

// Watch is that process.
func Watch(ctx context.Context, pid int) error {
	for isScrcpy(pid) {
		time.Sleep(300 * time.Millisecond)
	}
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	release, err := state.Lock(dir)
	if err != nil {
		return nil // `phone down` closed the window and is doing this.
	}
	defer release()
	st, err := state.Load(dir)
	if err != nil || st.ScrcpyPID != pid {
		return nil
	}
	return Down(ctx, st.StationIface)
}

// Recover clears up a session that a crash or a restart left behind.
func Recover(ctx context.Context) error {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	release, err := state.Lock(dir)
	if err != nil {
		return nil
	}
	defer release()
	if st, err := state.Load(dir); err != nil || alive(st) {
		return nil
	}
	return Down(ctx, "wlan0")
}

// Down tears the session down. With no session file it still tries to return
// wlan0 to NetworkManager, which is the state a crashed run can leave behind.
func Down(ctx context.Context, iface string) error {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	st, err := state.Load(dir)
	if err != nil {
		fmt.Println("no session file; checking the interface state")
		_, _ = executil.Sudo(ctx, "nmcli", "device", "set", iface, "managed", "yes")
		return nil
	}
	if st.ScrcpyPID > 0 && isScrcpy(st.ScrcpyPID) {
		_ = syscall.Kill(st.ScrcpyPID, syscall.SIGTERM)
	}
	if st.Unlocked {
		unlock.Lock(ctx, st.ADBSerial)
	}
	_, _ = daemon.Ask(daemon.Request{Message: &daemon.Message{T: "leave"}})
	if st.ScrcpyPID > 0 {
		bread.Emit("control.stopped", struct{}{})
	}
	if st.ADBSerial != "" {
		_, _ = executil.Run(ctx, "adb", "disconnect", st.ADBSerial)
	}
	ws := fromState(st)
	if err := wifi.Down(ctx, ws); err != nil {
		fmt.Fprintf(os.Stderr, "phone: teardown was partial: %v\n", err)
	}
	if err := state.Clear(dir); err != nil {
		return err
	}
	fmt.Println("down")
	return nil
}

// Status prints the session and the live checks against it.
func Status(ctx context.Context) error {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	if s, err := daemon.Ask(daemon.Request{}); err != nil {
		fmt.Println(err)
	} else if s.Connected {
		fmt.Printf("phone: connected, battery %d%%\n", s.Level)
	} else {
		fmt.Println("phone: not connected")
	}
	st, err := state.Load(dir)
	if err != nil {
		fmt.Println("down (no session)")
		return nil
	}
	fmt.Printf("session: %s\n", filepathOr(dir))
	fmt.Printf("  supplicant: pid %d %s\n", st.SupplicantPID, running(st.SupplicantPID))
	if st.GroupIface != "" {
		fmt.Printf("  group: %s iface %s freq %d %s\n", st.SSID, st.GroupIface, st.Frequency, ifaceUp(st.GroupIface))
	}
	if st.StationSSID != "" {
		fmt.Printf("  station: %s at %s via %s\n", st.StationSSID, st.StationIP, or(st.StationRouter, "no gateway"))
	}
	if route, err := nm.DefaultRouteDev(ctx); err == nil {
		fmt.Printf("  default route: %s\n", or(route, "none"))
	}
	if st.PhoneIP != "" {
		fmt.Printf("  phone: %s adb %s\n", st.PhoneIP, or(st.ADBSerial, "not connected"))
	}
	if st.ScrcpyPID > 0 {
		fmt.Printf("  scrcpy: pid %d %s\n", st.ScrcpyPID, running(st.ScrcpyPID))
	}
	return nil
}

func toState(ws *wifi.Session) state.Session {
	st := state.Session{
		SupplicantPID: ws.SupplicantPID,
		ConfPath:      ws.ConfPath,
		LogPath:       ws.LogPath,
		StationIface:  ws.StationIface,
		OwnedWLAN:     ws.OwnedWLAN,
		DHCPPid:       ws.DHCPPid,
		UFWAdded:      ws.UFWAdded,
	}
	if ws.Group != nil {
		st.GroupIface = ws.Group.Iface
		st.SSID = ws.Group.SSID
		st.Passphrase = ws.Group.Passphrase
		st.Frequency = ws.Group.Frequency
		st.GroupMAC = ws.Group.MAC
	}
	if ws.Station != nil {
		st.StationSSID = ws.Station.SSID
		st.StationIP = ws.Station.IP
		st.StationRouter = ws.Station.Router
		st.StationMetric = ws.Station.Metric
		st.StationRoute = ws.Station.Created
	}
	return st
}

func fromState(st state.Session) *wifi.Session {
	ws := &wifi.Session{
		SupplicantPID: st.SupplicantPID,
		ConfPath:      st.ConfPath,
		LogPath:       st.LogPath,
		StationIface:  st.StationIface,
		OwnedWLAN:     st.OwnedWLAN,
		DHCPPid:       st.DHCPPid,
		UFWAdded:      st.UFWAdded,
	}
	if st.GroupIface != "" {
		ws.Group = &wifi.Group{Iface: st.GroupIface, SSID: st.SSID, Passphrase: st.Passphrase, Frequency: st.Frequency, MAC: st.GroupMAC}
	}
	if st.StationSSID != "" {
		ws.Station = &wifi.Station{SSID: st.StationSSID, IP: st.StationIP, Router: st.StationRouter, Metric: st.StationMetric, Created: st.StationRoute}
	}
	return ws
}

func adbConnect(ctx context.Context, serial string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		res, err := executil.Run(ctx, "adb", "connect", serial)
		text := res.Stdout + res.Stderr
		if err == nil && (strings.Contains(text, "connected to") || strings.Contains(text, "already connected")) {
			out, derr := executil.Output(ctx, "adb", "devices")
			if derr == nil && strings.Contains(out, serial+"\tdevice") {
				return nil
			}
			last = fmt.Errorf("adb connected but the device is not authorized yet")
		} else if err != nil {
			last = err
		} else {
			last = fmt.Errorf("%s", strings.TrimSpace(text))
		}
		time.Sleep(2 * time.Second)
	}
	if last == nil {
		last = fmt.Errorf("timed out")
	}
	return fmt.Errorf("adb connect %s: %w", serial, last)
}

func startScrcpy(dir, serial string, keepOn bool) (int, error) {
	out, err := os.OpenFile(filepath.Join(dir, "scrcpy.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	args := []string{"--stay-awake", "--window-title=Phone", "--serial", serial}
	if keepOn {
		args = append(args, "--keep-active")
	} else {
		args = append(args, "--turn-screen-off")
	}
	cmd := exec.Command("scrcpy", args...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.Env = os.Environ()
	if os.Getenv("SDL_VIDEO_DRIVER") == "" {
		cmd.Env = append(cmd.Env, "SDL_VIDEO_DRIVER=wayland,x11")
	}
	if os.Getenv("SDL_APP_ID") == "" {
		cmd.Env = append(cmd.Env, "SDL_APP_ID=breadpair-phone", "SDL_APP_NAME=Phone")
	}
	if os.Getenv("SCRCPY_ICON_DIR") == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir := filepath.Join(home, ".local/share/breadpair/icons")
			if _, err := os.Stat(filepath.Join(dir, "scrcpy.png")); err == nil {
				cmd.Env = append(cmd.Env, "SCRCPY_ICON_DIR="+dir)
			}
		}
	}
	// Its own session, so it outlives the terminal that ran `phone up`.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	died := make(chan error, 1)
	go func() { died <- cmd.Wait() }()
	select {
	case <-died:
		text, _ := os.ReadFile(out.Name())
		return 0, fmt.Errorf("it exited at once\n%s", strings.TrimSpace(string(text)))
	case <-time.After(3 * time.Second):
		return cmd.Process.Pid, nil
	}
}

func isScrcpy(pid int) bool {
	name, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	return err == nil && strings.TrimSpace(string(name)) == "scrcpy"
}

func alive(st state.Session) bool {
	return st.SupplicantPID > 0 && running(st.SupplicantPID) == "running" && ifaceUp(st.GroupIface) == "up"
}

func running(pid int) string {
	if pid <= 0 {
		return "not running"
	}
	// The supplicant runs as root, so signal 0 comes back EPERM and proves
	// nothing. Ask proc whether the pid exists.
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err != nil {
		return "not running"
	}
	return "running"
}

func ifaceUp(name string) string {
	if name == "" {
		return "down"
	}
	ifi, err := net.InterfaceByName(name)
	if err != nil || ifi.Flags&net.FlagUp == 0 {
		return "down"
	}
	return "up"
}

func or(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func filepathOr(dir string) string { return dir }
