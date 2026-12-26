// Command phone brings up a Wi-Fi Direct session to the breadpair companion
// and mirrors its screen with scrcpy.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"breadway.dev/breadpair/internal/session"
	"breadway.dev/breadpair/internal/wifi"
)

func main() {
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
	case "status":
		err = session.Status(ctx)
	case "dhcp4":
		// Hidden: `phone dhcp4 <iface>` is re-execed as root by the station
		// setup, because the DHCP client port is privileged.
		if len(os.Args) != 3 {
			err = fmt.Errorf("usage: phone dhcp4 <iface>")
			break
		}
		err = wifi.PrintLease(ctx, os.Args[2])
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
	fs.BoolVar(&opt.SkipBLE, "skip-ble", false, "skip Bluetooth discovery and just bring the group up")
	fs.BoolVar(&opt.NoScrcpy, "no-scrcpy", false, "connect adb but do not launch scrcpy")
	fs.StringVar(&opt.Wake, "wake", "", "host:port of the companion on Tailscale, skips BLE")
	fs.StringVar(&opt.Adapter, "adapter", opt.Adapter, "Bluetooth adapter")
	fs.DurationVar(&opt.BLETimeout, "ble-timeout", opt.BLETimeout, "how long to scan for the companion")
	fs.DurationVar(&opt.JoinTimeout, "join-timeout", opt.JoinTimeout, "how long to wait for the phone to take a DHCP lease")
	fs.DurationVar(&opt.ADBTimeout, "adb-timeout", opt.ADBTimeout, "how long to wait for adb")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	return session.Up(ctx, opt)
}

func down(ctx context.Context, args []string) error {
	iface := "wlan0"
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	fs.StringVar(&iface, "iface", iface, "station interface")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return session.Down(ctx, iface)
}

func usage() {
	fmt.Fprintf(os.Stderr, `phone - Wi-Fi Direct mirror of the breadpair companion

usage:
  phone up [flags]     find the phone, start the group, connect adb, launch scrcpy
  phone down           stop scrcpy, remove the group, give Wi-Fi back to NetworkManager
  phone status         show the live session

up flags:
  -iface wlan0         station interface
  -ssid NAME           reconnect this saved network (default: first that associates)
  -skip-ble            do not scan for the companion first
  -wake HOST:PORT      send the credentials over Tailscale instead of BLE
  -no-scrcpy           stop after adb is connected
  -adapter hci0        Bluetooth adapter
  -ble-timeout 25s
  -join-timeout 90s
  -adb-timeout 40s

The normal Wi-Fi connection is reconnected on the same supplicant that runs the
group, so internet stays up. State and the group passphrase live in
~/.local/state/breadpair, mode 600.
`)
}
