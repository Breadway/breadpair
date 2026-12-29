// Command phone links the laptop to the breadpair companion: notifications and
// events over Bluetooth, and the phone screen over Wi-Fi Direct.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"breadway.dev/breadpair/internal/daemon"
	"breadway.dev/breadpair/internal/helper"
	"breadway.dev/breadpair/internal/pairing"
	"breadway.dev/breadpair/internal/session"
	"breadway.dev/breadpair/internal/setup"
	"breadway.dev/breadpair/internal/state"
	"breadway.dev/breadpair/internal/unlock"
)

func main() {
	if filepath.Base(os.Args[0]) == "breadpair-helper" {
		if err := helper.Main(os.Args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "breadpair-helper: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "up":
		err = up(ctx, os.Args[2:])
	case "down":
		err = down(ctx, os.Args[2:])
	case "toggle":
		// A second press while connecting means stop.
		if cancelRunning() {
			break
		}
		if session.Live() {
			err = down(ctx, nil)
		} else {
			err = up(ctx, nil)
		}
		if err != nil {
			// A key has no terminal to show the error in.
			_ = exec.Command("notify-send", "--app-name=Phone", "Phone", err.Error()).Run()
		}
	case "status":
		err = session.Status(ctx)
	case "setup":
		err = setup.Setup(ctx, adapter)
	case "doctor":
		err = setup.Doctor(ctx)
	case "daemon":
		err = runDaemon(ctx)
	case "pair":
		err = pair(ctx)
	case "pin":
		err = pin(ctx, os.Args[2:])
	case "prepare":
		if err = pairing.Prepare(ctx); err == nil {
			fmt.Println("ready; adb listens on port 5555 on every network until the phone restarts")
		}
	case "watch":
		// Hidden: started by `phone up` to clean up after the window closes.
		var pid int
		if len(os.Args) == 3 {
			pid, _ = strconv.Atoi(os.Args[2])
		}
		if pid <= 0 {
			err = fmt.Errorf("usage: phone watch <pid>")
			break
		}
		err = session.Watch(context.Background(), pid)
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "phone: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "phone: %v\n", err)
		os.Exit(1)
	}
}

func up(ctx context.Context, args []string) error {
	opt := session.DefaultOptions()
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	fs.StringVar(&opt.Iface, "iface", opt.Iface, "station interface")
	fs.StringVar(&opt.StationSSID, "ssid", "", "saved Wi-Fi network to reconnect (default: first that associates)")
	fs.BoolVar(&opt.NoScrcpy, "no-scrcpy", false, "connect adb but do not open the panel")
	fs.DurationVar(&opt.LinkTimeout, "link-timeout", opt.LinkTimeout, "how long to wait for the phone over Bluetooth")
	fs.DurationVar(&opt.JoinTimeout, "join-timeout", opt.JoinTimeout, "how long to wait for the phone to take a DHCP lease")
	fs.DurationVar(&opt.ADBTimeout, "adb-timeout", opt.ADBTimeout, "how long to wait for adb")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	return locked(func() error { return session.Up(ctx, opt) })
}

func down(ctx context.Context, args []string) error {
	iface := "wlan0"
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	fs.StringVar(&iface, "iface", iface, "station interface")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cancelRunning()
	// The window watcher may be part way through the same teardown.
	for range 200 {
		if release, err := lock(); err == nil {
			release()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return locked(func() error { return session.Down(ctx, iface) })
}

func lock() (func(), error) {
	dir, err := state.Dir()
	if err != nil {
		return nil, err
	}
	return state.Lock(dir)
}

// cancelRunning signals another phone command that holds the lock. A teardown
// ignores the signal; a connection in progress stops and cleans up.
func cancelRunning() bool {
	if release, err := lock(); err == nil {
		release()
		return false
	}
	dir, err := state.Dir()
	if err != nil {
		return false
	}
	pid := state.Holder(dir)
	// The service also takes the lock while it cleans up, and must not be
	// signalled.
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	args := strings.Split(string(raw), "\x00")
	if err != nil || len(args) < 2 || (args[1] != "up" && args[1] != "toggle") {
		return false
	}
	return syscall.Kill(pid, syscall.SIGTERM) == nil
}

func locked(fn func() error) error {
	release, err := lock()
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

const adapter = "hci0"

func runDaemon(ctx context.Context) error {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	if err := setup.InstallIcon(); err != nil {
		fmt.Fprintf(os.Stderr, "phone: install the icon: %v\n", err)
	}
	key, err := pairing.Key(dir)
	if err != nil {
		// A package install enables the service before anything is paired.
		fmt.Fprintf(os.Stderr, "phone: %v\n", err)
		for err != nil {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(5 * time.Second):
			}
			key, err = pairing.Key(dir)
		}
	}
	if err := session.Recover(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "phone: clean up the last session: %v\n", err)
	}
	return daemon.Run(ctx, adapter, key)
}

func pair(ctx context.Context) error {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	if err := pairing.Pair(ctx, dir, adapter); err != nil {
		return err
	}
	fmt.Println("paired; restart 'phone daemon' so it uses the new key")
	return nil
}

func pin(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "forget" {
		unlock.Forget(ctx)
		fmt.Println("the PIN is no longer saved")
		return nil
	}
	if len(args) == 1 && args[0] == "stdin" {
		// The app sends it this way, so that it is never in a process list.
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read the PIN: %w", err)
		}
		return unlock.Save(ctx, strings.TrimSpace(line))
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: phone pin [forget|stdin]")
	}
	cmd := exec.CommandContext(ctx, "systemd-ask-password", "Phone PIN:")
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("read the PIN: %w", err)
	}
	if err := unlock.Save(ctx, strings.TrimSpace(string(out))); err != nil {
		return err
	}
	fmt.Println("saved in the keyring; phone up now unlocks the phone, and phone down locks it")
	return nil
}

func usage() {
	fmt.Fprint(os.Stderr, `phone - control the paired phone over Bluetooth and Wi-Fi Direct

usage:
  phone up [flags]     find the phone, start the direct link, open the panel
  phone down           close the panel and the direct link, give Wi-Fi back
  phone toggle         up or down, for a key
  phone status         show the phone and the live session
  phone daemon         hold the Bluetooth link, notifications and bread events
  phone pair           share the link key over USB, once
  phone pin [forget]   save the PIN, so that phone up unlocks the phone
  phone setup          install the service and pair a phone on USB
  phone doctor         check what is missing or broken
  phone prepare        over USB, after each phone restart: allow adb over the network

up flags:
  -iface wlan0         Wi-Fi interface
  -ssid NAME           saved network to reconnect (default: the one in use)
  -no-scrcpy           stop after adb is connected
  -link-timeout 30s
  -join-timeout 45s
  -adb-timeout 15s
`)
}
