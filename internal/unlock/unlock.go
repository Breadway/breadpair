// Package unlock enters the phone's PIN when a control session starts. The PIN
// lives in the desktop keyring, and only if the user saved one.
package unlock

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"breadway.dev/breadpair/internal/executil"
)

var attributes = []string{"service", "breadpair", "account", "pin"}

// Check says whether a PIN can be typed. Digits only, so that nothing in it
// can mean something to the phone's shell.
func Check(pin string) error {
	if len(pin) < 4 || len(pin) > 17 || strings.Trim(pin, "0123456789") != "" {
		return errors.New("a PIN is 4 to 17 digits")
	}
	return nil
}

// Save puts the PIN in the keyring.
func Save(ctx context.Context, pin string) error {
	if err := Check(pin); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "secret-tool", append([]string{"store", "--label=Phone PIN (breadpair)"}, attributes...)...)
	cmd.Stdin = strings.NewReader(pin)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("save the PIN in the keyring: %w %s", err, out)
	}
	return nil
}

// Forget removes it. A PIN that was never saved is fine.
func Forget(ctx context.Context) {
	_ = exec.CommandContext(ctx, "secret-tool", append([]string{"clear"}, attributes...)...).Run()
}

func load(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "secret-tool", append([]string{"lookup"}, attributes...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Saved reports whether a PIN is in the keyring.
func Saved(ctx context.Context) bool { return load(ctx) != "" }

// Phone unlocks the phone and reports whether it did. Without a saved PIN, or
// if the phone is unlocked already, it does nothing. A PIN that is saved but
// does not unlock the phone is removed, so it cannot lock the user out.
func Phone(ctx context.Context, serial string) (bool, error) {
	pin := load(ctx)
	if pin == "" {
		return false, nil
	}
	if err := Check(pin); err != nil {
		return false, err
	}
	is, err := locked(ctx, serial)
	if err != nil || !is {
		return false, err
	}
	// Waking alone shows the fingerprint prompt on this phone. A swipe up
	// from the lower half of the lock screen is what opens the PIN pad.
	w, h, err := screenSize(ctx, serial)
	if err != nil {
		return false, err
	}
	if _, err := shell(ctx, serial, "input keyevent 224", ""); err != nil {
		return false, err
	}
	time.Sleep(700 * time.Millisecond)
	swipe := fmt.Sprintf("input swipe %d %d %d %d 300", w/2, h*72/100, w/2, h*22/100)
	if _, err := shell(ctx, serial, swipe, ""); err != nil {
		return false, err
	}
	if !waitForField(ctx, serial, "pinEntry", 3*time.Second) {
		note(ctx, "PIN pad did not appear after waking the phone")
		return false, errors.New("the lock screen did not show its PIN pad; the saved PIN was kept")
	}
	// adbd logs the command it is given, so the PIN goes in on stdin. The
	// PIN pad submits by itself once the right number of digits is in, so
	// nothing is pressed after this.
	if _, err := shell(ctx, serial, `read -r p; input text "$p"`, pin+"\n"); err != nil {
		return false, err
	}
	for range 15 {
		time.Sleep(300 * time.Millisecond)
		if is, err := locked(ctx, serial); err == nil && !is {
			note(ctx, "unlocked")
			return true, nil
		}
	}
	// Trying a wrong PIN on every connection would lock the user out.
	Forget(ctx)
	note(ctx, "still locked after entering the PIN; the PIN was removed")
	return false, errors.New("the saved PIN did not unlock the phone, so it was removed; run 'phone pin' to save it again")
}

func waitForField(ctx context.Context, serial, id string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := shell(ctx, serial, `uiautomator dump /data/local/tmp/breadpair-ui.xml >/dev/null 2>&1; grep -c 'resource-id="com.android.systemui:id/`+id+`"' /data/local/tmp/breadpair-ui.xml; rm -f /data/local/tmp/breadpair-ui.xml`, "")
		if err == nil && strings.TrimSpace(out) != "0" {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

func screenSize(ctx context.Context, serial string) (int, int, error) {
	out, err := shell(ctx, serial, "wm size", "")
	if err != nil {
		return 0, 0, err
	}
	return parseSize(out)
}

func parseSize(out string) (int, int, error) {
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Physical size: "); ok {
			w, h, ok := strings.Cut(v, "x")
			var width, height int
			if _, err := fmt.Sscanf(w, "%d", &width); err == nil {
				if _, err := fmt.Sscanf(h, "%d", &height); err == nil && ok && width > 0 && height > 0 {
					return width, height, nil
				}
			}
		}
	}
	return 0, 0, errors.New("the phone did not say its screen size")
}

// note keeps a short history for the user to look at when unlocking fails
// from a key, where there is no terminal to show the error in.
func note(ctx context.Context, msg string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(home, ".local/state/breadpair/unlock.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), msg)
}

// Lock turns the phone's screen off, which locks it.
func Lock(ctx context.Context, serial string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = shell(ctx, serial, "input keyevent 223", "")
}

func locked(ctx context.Context, serial string) (bool, error) {
	out, err := executil.Output(ctx, "adb", "-s", serial, "shell", "dumpsys trust")
	if err != nil {
		return false, err
	}
	return isLocked(out)
}

func isLocked(trust string) (bool, error) {
	for _, line := range strings.Split(trust, "\n") {
		if strings.Contains(line, "(current)") {
			switch {
			case strings.Contains(line, "deviceLocked=1"):
				return true, nil
			case strings.Contains(line, "deviceLocked=0"):
				return false, nil
			}
		}
	}
	return false, errors.New("the phone did not say whether it is locked")
}

func shell(ctx context.Context, serial, command, stdin string) (string, error) {
	cmd := exec.CommandContext(ctx, "adb", "-s", serial, "shell", command)
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("adb shell: %w %s", err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}
