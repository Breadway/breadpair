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
	clearFailure()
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

// Phone unlocks the phone and reports whether it did. If the phone is unlocked
// already it does nothing. A saved PIN that fails twice in a row is removed, so
// it cannot lock the user out.
func Phone(ctx context.Context, serial string) (bool, error) {
	pin := load(ctx)
	if pin == "" {
		if is, err := locked(ctx, serial); err == nil && is {
			return false, errors.New("the phone is locked and no PIN is saved; run 'phone pin' to unlock automatically")
		}
		return false, nil
	}
	if err := Check(pin); err != nil {
		return false, err
	}
	is, err := locked(ctx, serial)
	if err == nil && !is {
		clearFailure()
	}
	if err != nil || !is {
		return false, err
	}
	// Waking alone shows the fingerprint prompt on this phone. Asking for the
	// keyguard to be dismissed opens the PIN pad directly; the swipe is for
	// a phone that ignores that.
	if _, err := shell(ctx, serial, "input keyevent 224; wm dismiss-keyguard", ""); err != nil {
		return false, err
	}
	if !waitForPad(ctx, serial, 3*time.Second) {
		if _, err := shell(ctx, serial, swipeUp, ""); err != nil {
			return false, err
		}
		if !waitForPad(ctx, serial, 3*time.Second) {
			note("PIN pad did not appear after waking the phone")
			return false, errors.New("the lock screen did not show its PIN pad; the saved PIN was kept")
		}
	}
	// The pad is reported while it is still sliding in, and early digits are lost.
	time.Sleep(350 * time.Millisecond)
	// adbd logs the command it is given, so the PIN goes in on stdin. The
	// PIN pad submits by itself once the right number of digits is in, so
	// nothing is pressed after this.
	if _, err := shell(ctx, serial, `read -r p; input text "$p"`, pin+"\n"); err != nil {
		return false, err
	}
	stillLocked := false
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
		is, err := locked(ctx, serial)
		if err == nil && !is {
			clearFailure()
			note("unlocked")
			return true, nil
		}
		stillLocked = err == nil
		if err != nil {
			// adbd restarts as the phone unlocks.
			_, _ = executil.Run(ctx, "adb", "connect", serial)
		}
	}
	// A lost adb link proves nothing about the PIN.
	if !stillLocked || ctx.Err() != nil {
		note("could not tell whether the phone unlocked; the PIN was kept")
		return false, errors.New("could not tell whether the phone unlocked")
	}
	// Digits can be lost on a slow lock screen, so one failure proves little.
	// Trying a wrong PIN on every connection would lock the user out.
	if !failedBefore() {
		note("still locked after entering the PIN; it will be tried once more")
		return false, errors.New("the saved PIN did not unlock the phone; it will be tried once more next time")
	}
	Forget(context.Background())
	clearFailure()
	note("still locked after entering the PIN; the PIN was removed")
	return false, errors.New("the saved PIN did not unlock the phone, so it was removed; run 'phone pin' to save it again")
}

func failurePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local/state/breadpair/pin.failed")
}

// failedBefore reports whether the last attempt failed too, and records this
// one. If it cannot be recorded it counts as a second failure.
func failedBefore() bool {
	f, err := os.OpenFile(failurePath(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return true
	}
	f.Close()
	return false
}

func clearFailure() { _ = os.Remove(failurePath()) }

// swipeUp goes from the lower half of the lock screen, scaled to its size.
const swipeUp = `s=$(wm size); s=${s##* }; w=${s%x*}; h=${s#*x}; input swipe $((w/2)) $((h*72/100)) $((w/2)) $((h*22/100)) 200`

func waitForPad(ctx context.Context, serial string, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline) && ctx.Err() == nil; {
		out, err := shell(ctx, serial, "dumpsys activity service com.android.systemui/.SystemUIService", "")
		if err == nil && padShowing(out) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func padShowing(dump string) bool {
	return strings.Contains(dump, "mBouncerVisible=true") ||
		strings.Contains(dump, "isPrimaryBouncerShowingOrWillBeShowing=true")
}

// note keeps a short history for the user to look at when unlocking fails
// from a key, where there is no terminal to show the error in.
func note(msg string) {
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
