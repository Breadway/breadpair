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
	"breadway.dev/breadpair/internal/helper"
	"breadway.dev/breadpair/internal/nm"
	"breadway.dev/breadpair/internal/pairing"
	"breadway.dev/breadpair/internal/panel"
	"breadway.dev/breadpair/internal/state"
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

// The steps the loading window lists.
const (
	stepFind = iota
	stepLink
	stepJoin
	stepOpen
)

// Up runs the whole path. A live session is reported and left alone. A failure
// after the group is up tears it down again. Closing the loading window, or a
// signal, cancels.
func Up(ctx context.Context, opt Options) (err error) {
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	var existing *state.Session
	if st, err := state.Load(dir); err == nil {
		// We hold the lock, so a session without adb is one that died half way.
		if !alive(st) || st.ADBSerial == "" {
			if err := Down(ctx, opt.Iface); err != nil {
				return err
			}
		} else if opt.NoScrcpy || isPanel(st.ScrcpyPID) {
			fmt.Printf("already up: group %s on %s\n", st.SSID, st.GroupIface)
			return nil
		} else {
			existing = &st
		}
	}
	for _, tool := range []string{"nmcli", "iw", "ip", "adb"} {
		if err := executil.Look(tool); err != nil {
			return err
		}
	}

	var p *panel.Panel
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !opt.NoScrcpy {
		p, err = panel.Start(dir, unlock.Saved(ctx))
		if err != nil {
			return err
		}
		go func() {
			select {
			case <-p.Done():
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	linked := false
	// One handler, so the order is fixed: give Wi-Fi back first, then leave
	// the reason on screen.
	defer func() {
		if err == nil {
			return
		}
		cancelled := ctx.Err() != nil
		if linked {
			if st, lerr := state.Load(dir); lerr == nil && !cancelled {
				st.ScrcpyPID = 0
				_ = state.Save(dir, st)
			}
			_ = Down(ctx, opt.Iface)
		}
		if cancelled {
			if msg := p.LastError(); msg != "" {
				_ = exec.Command("notify-send", "--app-name=Phone", "Phone", msg).Run()
			}
			p.Close()
			err = nil
			return
		}
		p.Fail(ctx, err)
	}()

	if existing != nil {
		// A failure from here on has to give Wi-Fi back too.
		linked = true
		existing.ScrcpyPID = p.PID()
		if err := state.Save(dir, *existing); err != nil {
			return err
		}
		p.Step(stepOpen, "Reopening the phone screen")
		if err := adbConnect(ctx, existing.ADBSerial, opt.ADBTimeout); err != nil {
			return err
		}
		return mirror(ctx, dir, *existing, p)
	}

	p.Step(stepFind, "Looking for it over Bluetooth")
	if err := daemon.WaitConnected(ctx, opt.LinkTimeout); err != nil {
		return err
	}
	p.Step(stepLink, "Setting up Wi-Fi Direct")
	fmt.Println("phone found over Bluetooth")

	route, _ := nm.DefaultRouteDev(ctx)
	join := func(g *wifi.Group) error {
		_, err := daemon.Ask(daemon.Request{Message: &daemon.Message{T: "join", SSID: g.SSID, Passphrase: g.Passphrase}})
		return err
	}
	asked := false
	ws, err := wifi.Up(ctx, wifi.Config{
		StateDir:        dir,
		StationIface:    opt.Iface,
		StationSSID:     opt.StationSSID,
		HadDefaultRoute: route != "" && route != opt.Iface,
		OnGroup: func(g *wifi.Group) {
			p.Step(stepJoin, "Waiting for your phone to join")
			asked = join(g) == nil
		},
	})
	if err != nil {
		return fmt.Errorf("wifi: %w", err)
	}
	st := toState(ws)
	st.ScrcpyPID = p.PID()
	if err := state.Save(dir, st); err != nil {
		_ = wifi.Down(context.WithoutCancel(ctx), ws)
		return err
	}
	linked = true
	fmt.Printf("direct link %s on %d MHz\n", ws.Group.SSID, ws.Group.Frequency)

	if !asked {
		// Bluetooth can blink while the radio changes channel.
		if err := daemon.WaitConnected(ctx, opt.LinkTimeout); err != nil {
			return err
		}
		if err := join(ws.Group); err != nil {
			return err
		}
	}
	ip, _, err := wifi.WaitForLease(ctx, ws.Group.Iface, opt.JoinTimeout)
	if err != nil {
		return err
	}
	if !wifi.GroupNet().Contains(ip) {
		return fmt.Errorf("lease %s is outside the group subnet", ip)
	}
	fmt.Printf("phone joined at %s\n", ip)
	st.PhoneIP = ip.String()

	p.Step(stepOpen, "Connecting")
	serial := net.JoinHostPort(st.PhoneIP, pairing.ADBPort)
	if err := adbConnect(ctx, serial, opt.ADBTimeout); err != nil {
		return fmt.Errorf("%w\nAfter a phone restart, plug it in and run 'phone prepare'", err)
	}
	st.ADBSerial = serial
	if err := state.Save(dir, st); err != nil {
		return err
	}
	if opt.NoScrcpy {
		return nil
	}
	return mirror(ctx, dir, st, p)
}

// mirror unlocks the phone, then opens its screen behind the loading view.
func mirror(ctx context.Context, dir string, st state.Session, p *panel.Panel) error {
	p.Status("Unlocking")
	// Ends when adbd does.
	probe := exec.Command("adb", "-s", st.ADBSerial, "shell", "sleep 30")
	if err := probe.Start(); err != nil {
		return err
	}
	dropped := make(chan struct{})
	go func() {
		_ = probe.Wait()
		close(dropped)
	}()
	defer func() { _ = probe.Process.Kill() }()

	// Not cancelled part way: the phone has to end up known to be unlocked, so
	// that closing locks it again.
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	unlocked, err := unlock.Phone(uctx, st.ADBSerial)
	cancel()
	if unlocked {
		st.Unlocked = true
		if err := state.Save(dir, st); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "phone: %v\n", err)
		_ = exec.Command("notify-send", "--app-name=Phone", "Phone", err.Error()).Run()
	}
	if unlocked {
		// Unlocking switches the phone's USB mode, which restarts adbd and
		// would take a panel that was already connected down with it.
		select {
		case <-dropped:
			p.Status("Reconnecting")
			_, _ = executil.Run(ctx, "adb", "disconnect", st.ADBSerial)
			if err := adbConnect(ctx, st.ADBSerial, 10*time.Second); err != nil {
				return err
			}
		case <-time.After(1200 * time.Millisecond):
		}
	}
	if err := p.SetSerial(st.ADBSerial); err != nil {
		return fmt.Errorf("open the phone screen: %w", err)
	}
	p.Status("Opening your screen")
	p.Reveal()
	if err := watch(p.PID()); err != nil {
		return err
	}
	bread.Emit("control.started", struct{}{})
	fmt.Println("the phone screen is open")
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
	for isPanel(pid) {
		time.Sleep(300 * time.Millisecond)
	}
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	// `phone up` may not have let go of the lock yet. If `phone down` holds
	// it, the session is gone by the time the lock is free.
	release, err := state.Lock(dir)
	for deadline := time.Now().Add(20 * time.Second); err != nil && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
		release, err = state.Lock(dir)
	}
	if err != nil {
		return nil
	}
	defer release()
	st, err := state.Load(dir)
	if err != nil || st.ScrcpyPID != pid {
		return nil
	}
	err = Down(ctx, st.StationIface)
	// The window closed by itself, so say why once Wi-Fi is back.
	if msg := panel.LastError(dir); msg != "" {
		_ = exec.Command("notify-send", "--app-name=Phone", "Phone", msg).Run()
	}
	return err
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
	// Half a teardown leaves the laptop without Wi-Fi, so it is not cancelled.
	ctx = context.WithoutCancel(ctx)
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	st, err := state.Load(dir)
	if err != nil {
		fmt.Println("no session file; checking the interface state")
		_, _ = helper.Sudo(ctx, "managed", iface, "yes")
		return nil
	}
	if st.ScrcpyPID > 0 && isPanel(st.ScrcpyPID) {
		_ = syscall.Kill(st.ScrcpyPID, syscall.SIGTERM)
		// Let it stop the server while adb is still connected.
		for deadline := time.Now().Add(2 * time.Second); isPanel(st.ScrcpyPID) && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
		}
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
	_ = os.Remove(filepath.Join(dir, "panel.pipe"))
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
	fmt.Printf("session: %s\n", dir)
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
		fmt.Printf("  panel: pid %d %s\n", st.ScrcpyPID, running(st.ScrcpyPID))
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
		actx, cancel := context.WithTimeout(ctx, 3*time.Second)
		res, err := executil.Run(actx, "adb", "connect", serial)
		cancel()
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
		time.Sleep(100 * time.Millisecond)
	}
	if last == nil {
		last = fmt.Errorf("timed out")
	}
	return fmt.Errorf("adb connect %s: %w", serial, last)
}

func isPanel(pid int) bool {
	name, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(name)) {
	case "panel", "breadpair-panel":
		return true
	}
	return false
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
