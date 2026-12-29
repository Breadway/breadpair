// Package helper is the small root-side half of breadpair. It is installed
// root-owned at Path, sudoers allows only that path, and every action checks
// its arguments before running a fixed system command.
package helper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"breadway.dev/breadpair/internal/dhcp4"
)

// Path is the root-owned helper the sudoers rule allows.
const Path = "/usr/local/libexec/breadpair-helper"

const (
	runtimeDir = "/run/breadpair"
	wpaConf    = runtimeDir + "/wpa.conf"
	wpaLog     = runtimeDir + "/wpa.log"
	wpaPidFile = runtimeDir + "/wpa.pid"
	dhcpConf   = runtimeDir + "/dnsmasq.conf"
	dhcpLease  = runtimeDir + "/dnsmasq.leases"
	dhcpLog    = runtimeDir + "/dnsmasq.log"
	dhcpPid    = runtimeDir + "/dnsmasq.pid"
	profiles   = "/etc/NetworkManager/system-connections"

	binIp          = "/usr/bin/ip"
	binNmcli       = "/usr/bin/nmcli"
	binWpaCli      = "/usr/bin/wpa_cli"
	binWpaSupp     = "/usr/bin/wpa_supplicant"
	binDnsmasq     = "/usr/bin/dnsmasq"
	binUfw         = "/usr/bin/ufw"
	groupIP        = "192.168.49.1/24"
	groupListenIP  = "192.168.49.1"
	groupRange     = "192.168.49.10,192.168.49.50,255.255.255.0,12h"
	cleanPath      = "/usr/sbin:/usr/bin:/sbin:/bin"
	cleanHome      = "/root"
	helperLockName = "helper"
)

var ifaceName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)
var digits = regexp.MustCompile(`^[0-9]{1,10}$`)

// Check confirms the helper is installed, allowed and running as root.
func Check(ctx context.Context) error {
	_, err := sudo(ctx, "check")
	return err
}

// Sudo runs one helper action through sudo -n and returns its stdout.
func Sudo(ctx context.Context, args ...string) (string, error) {
	return sudo(ctx, args...)
}

func sudo(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "sudo", append([]string{"-n", Path}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

// run calls one of the fixed root commands with a clean environment.
func run(path string, args ...string) (string, error) {
	cmd := exec.Command(path, args...)
	cmd.Env = []string{"PATH=" + cleanPath, "HOME=" + cleanHome, "LC_ALL=C"}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("%s %s: %s", filepath.Base(path), strings.Join(args, " "), msg)
	}
	return out.String(), nil
}

// Main runs one helper action. It is called before the phone CLI when the
// binary is installed under the helper name.
func Main(args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("the helper must be run as root by sudo")
	}
	if len(args) == 0 {
		return errors.New("missing action")
	}
	action, args := args[0], args[1:]
	if err := validate(action, args); err != nil {
		return err
	}
	return dispatch(action, args)
}

// validate checks every argument before anything is run.
func validate(action string, args []string) error {
	want := func(name string, n int) error {
		if len(args) != n {
			return fmt.Errorf("%s needs %d argument(s), got %d", name, n, len(args))
		}
		return nil
	}
	switch action {
	case "check":
		return want(action, 0)
	case "wpa-cli":
		if len(args) < 2 {
			return errors.New("wpa-cli needs an interface and a command")
		}
		return validateWpaCli(args[0], args[1:])
	case "supplicant-start":
		if err := want(action, 1); err != nil {
			return err
		}
		return stationIface(args[0])
	case "stop-supplicant":
		if err := want(action, 1); err != nil {
			return err
		}
		return pid(args[0])
	case "managed":
		if err := want(action, 2); err != nil {
			return err
		}
		if err := stationIface(args[0]); err != nil {
			return err
		}
		if args[1] != "yes" && args[1] != "no" {
			return fmt.Errorf("managed must be yes or no, got %q", args[1])
		}
		return nil
	case "wifi-connect":
		if err := want(action, 2); err != nil {
			return err
		}
		if err := stationIface(args[0]); err != nil {
			return err
		}
		return ssid(args[1])
	case "addr-set":
		if err := want(action, 2); err != nil {
			return err
		}
		if err := stationOrGroup(args[0]); err != nil {
			return err
		}
		return cidr(args[1])
	case "addr-flush":
		if err := want(action, 1); err != nil {
			return err
		}
		return stationIface(args[0])
	case "link-up":
		if err := want(action, 1); err != nil {
			return err
		}
		return groupIface(args[0])
	case "route-set-default":
		if err := want(action, 3); err != nil {
			return err
		}
		if err := stationIface(args[0]); err != nil {
			return err
		}
		if err := ipv4(args[1]); err != nil {
			return err
		}
		if args[2] != "100" && args[2] != "600" {
			return fmt.Errorf("metric must be 100 or 600, got %q", args[2])
		}
		return nil
	case "route-del-default":
		if err := want(action, 2); err != nil {
			return err
		}
		if err := stationIface(args[0]); err != nil {
			return err
		}
		return ipv4(args[1])
	case "ufw-allow", "ufw-remove":
		if err := want(action, 1); err != nil {
			return err
		}
		return groupIface(args[0])
	case "dhcp-start":
		if err := want(action, 1); err != nil {
			return err
		}
		return groupIface(args[0])
	case "stop-dhcp":
		if err := want(action, 1); err != nil {
			return err
		}
		return pid(args[0])
	case "dhcp4":
		if err := want(action, 1); err != nil {
			return err
		}
		return stationIface(args[0])
	case "nm-profiles":
		return want(action, 0)
	default:
		return fmt.Errorf("unknown action %q", action)
	}
}

func stationIface(s string) error {
	if !strings.HasPrefix(s, "wl") || !ifaceName.MatchString(s) {
		return fmt.Errorf("not a wireless interface: %q", s)
	}
	return nil
}

func p2pDevIface(s string) error {
	if !strings.HasPrefix(s, "p2p-dev-wl") || !ifaceName.MatchString(s) {
		return fmt.Errorf("not a p2p device interface: %q", s)
	}
	return nil
}

func groupIface(s string) error {
	if !strings.HasPrefix(s, "p2p-wl") || !ifaceName.MatchString(s) || !strings.Contains(s, "-") {
		return fmt.Errorf("not a p2p group interface: %q", s)
	}
	parts := strings.Split(s, "-")
	if len(parts) < 3 || parts[len(parts)-1] == "" {
		return fmt.Errorf("not a p2p group interface: %q", s)
	}
	if _, err := strconv.Atoi(parts[len(parts)-1]); err != nil {
		return fmt.Errorf("not a p2p group interface: %q", s)
	}
	return nil
}

func stationOrGroup(s string) error {
	if strings.HasPrefix(s, "p2p-") {
		return groupIface(s)
	}
	return stationIface(s)
}

func pid(s string) error {
	if !digits.MatchString(s) {
		return fmt.Errorf("bad pid: %q", s)
	}
	n, _ := strconv.Atoi(s)
	if n <= 1 {
		return fmt.Errorf("bad pid: %q", s)
	}
	return nil
}

func ipv4(s string) error {
	ip := net.ParseIP(s)
	if ip == nil || ip.To4() == nil {
		return fmt.Errorf("bad IPv4 address: %q", s)
	}
	return nil
}

func cidr(s string) error {
	ip, _, err := net.ParseCIDR(s)
	if err != nil || ip.To4() == nil {
		return fmt.Errorf("bad IPv4 CIDR: %q", s)
	}
	return nil
}

func ssid(s string) error {
	if len(s) == 0 || len(s) > 32 || strings.HasPrefix(s, "-") {
		return fmt.Errorf("bad network name")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return fmt.Errorf("bad network name")
		}
	}
	return nil
}

func validFreq(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil || (n < 2412 || n > 2484) && (n < 4910 || n > 5925) {
		return fmt.Errorf("bad frequency: %q", s)
	}
	return nil
}

func wpaValue(key, value string) error {
	if len(value) == 0 || len(value) > 130 {
		return fmt.Errorf("bad value for %s", key)
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return fmt.Errorf("bad character in %s", key)
		}
	}
	switch key {
	case "ssid", "psk":
		if len(value) < 3 || value[0] != '"' || value[len(value)-1] != '"' {
			return fmt.Errorf("%s must be quoted", key)
		}
	case "scan_ssid":
		if value != "0" && value != "1" {
			return fmt.Errorf("scan_ssid must be 0 or 1")
		}
	case "scan_freq":
		return validFreq(value)
	default:
		return fmt.Errorf("network key %q is not allowed", key)
	}
	return nil
}

func validateWpaCli(iface string, args []string) error {
	if !strings.HasPrefix(iface, "p2p-dev-") {
		if err := groupIface(iface); err != nil {
			if err := stationIface(iface); err != nil {
				return fmt.Errorf("bad wpa interface: %q", iface)
			}
		}
	} else if err := p2pDevIface(iface); err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("wpa-cli needs a command")
	}
	switch args[0] {
	case "ping", "status", "add_network", "p2p_get_passphrase":
		if len(args) != 1 {
			return fmt.Errorf("wpa-cli %s takes no arguments", args[0])
		}
	case "remove_network":
		if len(args) != 2 || (args[1] != "all" && !digits.MatchString(args[1])) {
			return errors.New("remove_network needs 'all' or a network id")
		}
	case "select_network":
		if len(args) != 2 || !digits.MatchString(args[1]) {
			return errors.New("select_network needs a network id")
		}
	case "set_network":
		if len(args) != 4 || !digits.MatchString(args[1]) {
			return errors.New("set_network needs an id, a key and a value")
		}
		return wpaValue(args[2], args[3])
	case "p2p_group_add":
		if len(args) != 2 || !strings.HasPrefix(args[1], "freq=") {
			return errors.New("p2p_group_add needs freq=<MHz>")
		}
		return validFreq(strings.TrimPrefix(args[1], "freq="))
	case "p2p_group_remove":
		if len(args) != 2 {
			return errors.New("p2p_group_remove needs a group interface")
		}
		return groupIface(args[1])
	default:
		return fmt.Errorf("wpa-cli command %q is not allowed", args[0])
	}
	return nil
}

func dispatch(action string, args []string) error {
	switch action {
	case "check":
		fmt.Println("ok")
		return nil
	case "wpa-cli":
		out, err := run(binWpaCli, append([]string{"-p", runtimeDir, "-i", args[0]}, args[1:]...)...)
		if err != nil {
			return err
		}
		fmt.Print(out)
		return nil
	case "supplicant-start":
		return startSupplicant(args[0])
	case "stop-supplicant":
		return stopProcess(args[0], wpaPidFile, "wpa_supplicant", wpaConf)
	case "managed":
		_, err := run(binNmcli, "device", "set", args[0], "managed", args[1])
		return err
	case "wifi-connect":
		_, err := run(binNmcli, "--wait", "15", "connection", "up", args[1], "ifname", args[0])
		return err
	case "addr-set":
		_, err := run(binIp, "addr", "replace", args[1], "dev", args[0])
		return err
	case "addr-flush":
		_, err := run(binIp, "addr", "flush", "dev", args[0])
		return err
	case "link-up":
		_, err := run(binIp, "link", "set", args[0], "up")
		return err
	case "route-set-default":
		_, err := run(binIp, "route", "replace", "default", "via", args[1], "dev", args[0], "metric", args[2])
		return err
	case "route-del-default":
		_, err := run(binIp, "route", "del", "default", "via", args[1], "dev", args[0])
		return err
	case "ufw-allow":
		_, err := run(binUfw, "allow", "in", "on", args[0], "comment", "breadpair")
		return err
	case "ufw-remove":
		_, err := run(binUfw, "delete", "allow", "in", "on", args[0])
		return err
	case "dhcp-start":
		return startDhcp(args[0])
	case "stop-dhcp":
		return stopProcess(args[0], dhcpPid, "dnsmasq", dhcpConf)
	case "dhcp4":
		return acquire(args[0])
	case "nm-profiles":
		return printProfiles()
	}
	return fmt.Errorf("unhandled action %q", action)
}

func startSupplicant(iface string) error {
	if err := os.RemoveAll(runtimeDir); err != nil {
		return fmt.Errorf("clear runtime directory: %w", err)
	}
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		return fmt.Errorf("make runtime directory: %w", err)
	}
	body := `ctrl_interface=DIR=/run/breadpair
update_config=0
device_name=breadpair
device_type=1-0050F204-1
config_methods=virtual_push_button keypad
p2p_go_intent=15
p2p_go_ht40=1
p2p_go_vht=1
country=AU
p2p_listen_reg_class=81
p2p_listen_channel=6
`
	if err := os.WriteFile(wpaConf, []byte(body), 0o600); err != nil {
		return err
	}
	logFile, err := os.OpenFile(wpaLog, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd := exec.Command(binWpaSupp, "-Dnl80211", "-i", iface, "-c", wpaConf, "-f", wpaLog, "-t")
	cmd.Env = []string{"PATH=" + cleanPath, "HOME=" + cleanHome, "LC_ALL=C"}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start wpa_supplicant: %w", err)
	}
	id := cmd.Process.Pid
	_ = cmd.Process.Release()
	if err := os.WriteFile(wpaPidFile, []byte(strconv.Itoa(id)+"\n"), 0o644); err != nil {
		_ = syscall.Kill(id, syscall.SIGTERM)
		return err
	}
	fmt.Println(id)
	return nil
}

func startDhcp(iface string) error {
	if source, err := os.ReadFile(dhcpPid); err == nil {
		if id, err := strconv.Atoi(strings.TrimSpace(string(source))); err == nil && processMatches(id, "dnsmasq", dhcpConf) {
			return errors.New("dnsmasq is already running")
		}
	}
	body := fmt.Sprintf(`interface=%s
bind-interfaces
except-interface=lo
listen-address=%s
dhcp-range=%s
dhcp-option=3
dhcp-option=6
port=0
no-resolv
no-ping
dhcp-authoritative
dhcp-rapid-commit
log-dhcp
`, iface, groupListenIP, groupRange)
	if err := os.WriteFile(dhcpConf, []byte(body), 0o600); err != nil {
		return err
	}
	_ = os.Remove(dhcpLease)
	_ = os.Remove(dhcpPid)
	nobody, err := user.Lookup("nobody")
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(nobody.Uid)
	gid, _ := strconv.Atoi(nobody.Gid)
	for _, path := range []string{dhcpLease, dhcpLog} {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		f.Close()
		if err := os.Chown(path, uid, gid); err != nil {
			return err
		}
		if err := os.Chmod(path, 0o644); err != nil {
			return err
		}
	}
	if _, err := run(binDnsmasq, "-C", dhcpConf,
		"--dhcp-leasefile="+dhcpLease, "--log-facility="+dhcpLog, "--pid-file="+dhcpPid); err != nil {
		return fmt.Errorf("start dnsmasq: %w", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		raw, err := os.ReadFile(dhcpPid)
		if err == nil {
			if id, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && id > 1 {
				fmt.Println(id)
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errors.New("dnsmasq started but its pid file did not appear")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func processMatches(id int, comm, config string) bool {
	if id <= 1 {
		return false
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", id))
	if err != nil || strings.TrimSpace(string(raw)) != comm {
		return false
	}
	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", id))
	if err != nil {
		return false
	}
	return strings.Contains(string(cmdline), config)
}

func stopProcess(text, pidFile, comm, config string) error {
	want, err := strconv.Atoi(text)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	have, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || have != want {
		return fmt.Errorf("pid %d does not belong to %s", want, comm)
	}
	if !processMatches(want, comm, config) {
		return nil
	}
	if err := syscall.Kill(want, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	_ = os.Remove(pidFile)
	return nil
}

func acquire(iface string) error {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-sig:
			cancel()
		case <-ctx.Done():
		}
	}()
	lease, err := dhcp4.Acquire(ctx, iface)
	if err != nil {
		return err
	}
	fmt.Printf("ip=%s\n", lease.IP)
	if lease.Mask != nil {
		fmt.Printf("mask=%s\n", net.IP(lease.Mask).To4())
	}
	if lease.Router != nil {
		fmt.Printf("router=%s\n", lease.Router)
	}
	for _, dns := range lease.DNS {
		fmt.Printf("dns=%s\n", dns)
	}
	if lease.Server != nil {
		fmt.Printf("server=%s\n", lease.Server)
	}
	fmt.Printf("seconds=%d\n", lease.Seconds)
	return nil
}

func printProfiles() error {
	entries, err := os.ReadDir(profiles)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("list saved networks: %w", err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".nmconnection") {
			continue
		}
		path := filepath.Join(profiles, e.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", e.Name(), err)
		}
		fmt.Printf("%s\n", raw)
	}
	return nil
}
