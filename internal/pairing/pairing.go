// Package pairing does the steps that need the USB cable: sharing the link key
// once, and turning on adb over the network after each phone restart.
package pairing

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"breadway.dev/breadpair/internal/executil"
	"breadway.dev/breadpair/internal/link"
)

const (
	pkg  = "dev.breadway.breadpair"
	file = "pair.json"

	// ADBPort is where adbd listens after Prepare.
	ADBPort = "5555"
)

type pair struct {
	Key    []byte `json:"key"`
	Laptop string `json:"laptop"`
}

// Key reads the key saved by Pair.
func Key(dir string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, file))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("no phone is paired; plug it in and run 'phone pair'")
	}
	if err != nil {
		return nil, err
	}
	var p pair
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return p.Key, nil
}

// Pair makes a new key, gives it to the companion over USB, and saves it.
func Pair(ctx context.Context, dir, adapter string) error {
	serial, err := USB(ctx)
	if err != nil {
		return err
	}
	if _, err := executil.Run(ctx, "adb", "-s", serial, "shell", "pm", "path", pkg); err != nil {
		return errors.New("the companion app is not installed; see the README")
	}
	out, err := executil.Output(ctx, "busctl", "--json=short", "get-property",
		"org.bluez", "/org/bluez/"+adapter, "org.bluez.Adapter1", "Address")
	if err != nil {
		return fmt.Errorf("Bluetooth address: %w", err)
	}
	var addr struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &addr); err != nil {
		return err
	}
	p := pair{Key: make([]byte, link.KeySize), Laptop: addr.Data}
	if _, err := rand.Read(p.Key); err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}

	for _, perm := range []string{"BLUETOOTH_CONNECT", "NEARBY_WIFI_DEVICES", "POST_NOTIFICATIONS", "ACCESS_COARSE_LOCATION", "ACCESS_FINE_LOCATION"} {
		if _, err := executil.Run(ctx, "adb", "-s", serial, "shell", "pm", "grant", pkg, "android.permission."+perm); err != nil {
			fmt.Fprintf(os.Stderr, "phone: grant %s on the phone by hand: %v\n", perm, err)
		}
	}
	for _, args := range [][]string{
		{"cmd", "notification", "allow_listener", pkg + "/" + pkg + ".Notifications"},
		{"cmd", "deviceidle", "whitelist", "+" + pkg},
		{"am", "start", "-n", pkg + "/.MainActivity"},
	} {
		if _, err := executil.Run(ctx, append([]string{"adb", "-s", serial, "shell"}, args...)...); err != nil {
			return err
		}
	}
	time.Sleep(2 * time.Second)

	// On stdin, so the key is never in a process list.
	cmd := exec.CommandContext(ctx, "adb", "-s", serial, "shell", "content", "write", "--uri", "content://"+pkg+".pair/key")
	cmd.Stdin = bytes.NewReader(raw)
	if msg, err := cmd.CombinedOutput(); err != nil || strings.Contains(string(msg), "Error") {
		return fmt.Errorf("give the key to the phone: %v %s", err, msg)
	}
	tmp := filepath.Join(dir, file+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, file))
}

// Prepare makes adbd listen on ADBPort until the phone restarts.
func Prepare(ctx context.Context) error {
	serial, err := USB(ctx)
	if err != nil {
		return err
	}
	_, err = executil.Run(ctx, "adb", "-s", serial, "tcpip", ADBPort)
	return err
}

// USB returns the one phone connected by cable.
func USB(ctx context.Context) (string, error) {
	out, err := executil.Output(ctx, "adb", "devices", "-l")
	if err != nil {
		return "", err
	}
	return usbSerial(out)
}

func usbSerial(devices string) (string, error) {
	var found []string
	for _, line := range strings.Split(devices, "\n") {
		f := strings.Fields(line)
		if len(f) > 2 && f[1] == "device" && strings.Contains(line, " usb:") {
			found = append(found, f[0])
		}
	}
	switch len(found) {
	case 0:
		return "", errors.New("no phone on USB; plug it in, unlock it, and allow USB debugging")
	case 1:
		return found[0], nil
	}
	return "", errors.New("more than one phone is on USB")
}
