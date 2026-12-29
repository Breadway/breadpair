// Package daemon holds the Bluetooth link to the phone. It publishes
// bread.phone.* events, obeys bread.command.phone.*, and lets the `phone`
// commands send messages over a local socket.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"breadway.dev/breadpair/internal/ble"
	"breadway.dev/breadpair/internal/bread"
	"breadway.dev/breadpair/internal/link"
	"breadway.dev/breadpair/internal/notify"
	"breadway.dev/breadpair/internal/settings"
)

// Message is what crosses the link. T names it; the other fields depend on it.
type Message struct {
	T          string   `json:"t"`
	SSID       string   `json:"ssid,omitempty"`
	Passphrase string   `json:"passphrase,omitempty"`
	Result     string   `json:"result,omitempty"`
	Level      int      `json:"level,omitempty"`
	Charging   bool     `json:"charging,omitempty"`
	Key        string   `json:"key,omitempty"`
	Package    string   `json:"package,omitempty"`
	App        string   `json:"app,omitempty"`
	Title      string   `json:"title,omitempty"`
	Text       string   `json:"text,omitempty"`
	Quiet      bool     `json:"quiet,omitempty"`
	HasOpen    bool     `json:"hasOpen,omitempty"`
	Actions    []Action `json:"actions,omitempty"`
	Index      int      `json:"index"` // 0 is a real action, so never omitted
	Reply      string   `json:"reply,omitempty"`
	// Replay marks a notification the phone sends again after reconnecting.
	// Keys lists every one it still has.
	Replay bool     `json:"replay,omitempty"`
	Keys   []string `json:"keys,omitempty"`
}

// Action is a notification button on the phone.
type Action struct {
	Index int    `json:"i"`
	Title string `json:"title"`
	Reply bool   `json:"reply"`
}

// Status is the reply to every request on the local socket.
type Status struct {
	Connected bool   `json:"connected"`
	Level     int    `json:"level"`
	Charging  bool   `json:"charging"`
	Error     string `json:"error,omitempty"`
	// Notifications is filled when the request asks for them, oldest first.
	Notifications []Message `json:"notifications,omitempty"`
}

// Request sends Message to the phone when it is set.
type Request struct {
	Message *Message `json:"message,omitempty"`
	List    bool     `json:"list,omitempty"`
}

type peer struct {
	device  string
	session *link.Session
	joiner  link.Joiner
	out     chan []byte
	stop    context.CancelFunc
	mtu     int
	proven  bool
}

type event struct {
	name string
	data any
}

// maxHeld is how many recent notifications can still be shown on request.
const maxHeld = 200

type daemon struct {
	ctx     context.Context
	key     []byte
	radio   *ble.Peripheral
	desktop *notify.Desktop
	advert  chan struct{}
	events  chan event
	popups  chan Message

	mu     sync.Mutex
	peer   *peer
	status Status
	held   map[string]Message
	order  []string
	synced bool // the phone has listed its notifications since we started
}

// Socket is where Ask reaches the daemon.
func Socket() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, "breadpair.sock")
}

func peerFile() string { return Socket() + ".peer" }

// Run serves until ctx ends.
func Run(ctx context.Context, adapter string, key []byte) error {
	if c, err := net.Dial("unix", Socket()); err == nil {
		c.Close()
		return errors.New("phone daemon is already running")
	}
	d := &daemon{
		ctx: ctx, key: key, held: map[string]Message{},
		advert: make(chan struct{}, 1), events: make(chan event, 256),
		popups: make(chan Message, 64),
	}
	desktop, err := notify.New(d.notifyAction)
	if err != nil {
		log.Printf("notifications are off: %v", err)
	}
	d.desktop = desktop

	// Chunk and Gone can fire as soon as Serve registers, before it returns.
	d.mu.Lock()
	d.radio, err = ble.Serve(ctx, adapter, d)
	d.mu.Unlock()
	if err != nil {
		return err
	}
	defer d.radio.Close()

	// BlueZ keeps the connection when this process goes away, and the phone
	// would wait on it forever. Drop one left by a crash, and ours on exit.
	if old, err := os.ReadFile(peerFile()); err == nil {
		_ = d.radio.Disconnect(string(old))
	}
	defer func() {
		d.mu.Lock()
		p := d.peer
		d.mu.Unlock()
		if p != nil {
			_ = d.radio.Disconnect(p.device)
			_ = os.Remove(peerFile())
		}
	}()

	_ = os.Remove(Socket())
	l, err := net.Listen("unix", Socket())
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(Socket(), 0o600); err != nil {
		return err
	}
	go d.serve(l)
	go d.publish()
	go d.popup()
	go bread.Commands(ctx, d.command)

	d.readvertise()
	log.Print("waiting for the phone")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-d.advert:
		case <-time.After(30 * time.Second):
		}
		d.mu.Lock()
		want := d.peer == nil
		d.mu.Unlock()
		if err := d.radio.Advertise(ctx, want); err != nil && ctx.Err() == nil {
			log.Print(err)
		}
	}
}

// publish keeps events in the order they happened.
func (d *daemon) publish() {
	for {
		select {
		case <-d.ctx.Done():
			return
		case e := <-d.events:
			bread.Emit(e.name, e.data)
		}
	}
}

func (d *daemon) emit(name string, data any) {
	select {
	case d.events <- event{name, data}:
	default:
		log.Printf("event %s dropped: breadd is not keeping up", name)
	}
}

// command handles bread.command.phone.<verb>. Nothing from the phone reaches
// the desktop unless a module asks for it with show.
func (d *daemon) command(verb string, data json.RawMessage) {
	switch verb {
	case "status":
		d.mu.Lock()
		s := d.status
		d.mu.Unlock()
		if s.Connected {
			d.emit("connected", struct{}{})
			d.emit("battery", map[string]any{"level": s.Level, "charging": s.Charging})
		} else {
			d.emit("disconnected", struct{}{})
		}
		return
	case "toggle":
		go d.runSelf("toggle")
		return
	}
	if verb != "show" && verb != "dismiss" {
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &in)
	d.mu.Lock()
	m, ok := d.held[in.ID]
	d.mu.Unlock()
	var err error
	switch {
	case !ok:
		err = errors.New("no notification with that id")
	case verb == "dismiss":
		err = d.send(Message{T: "dismiss", Key: m.Key})
	case d.desktop == nil:
		err = errors.New("no session bus")
	default:
		err = d.show(m)
	}
	if err != nil {
		d.emit(verb+".failed", map[string]any{"id": in.ID, "error": err.Error()})
		return
	}
	d.emit(verb+".done", map[string]any{"id": in.ID})
}

func (d *daemon) show(m Message) error {
	var actions []notify.Action
	for _, a := range m.Actions {
		actions = append(actions, notify.Action{Index: a.Index, Title: a.Title, Reply: a.Reply})
	}
	return d.desktop.Show(m.Key, m.App, m.Title, m.Text, m.Quiet, m.HasOpen, actions)
}

// popup shows the notifications of the apps the user picked, in order.
func (d *daemon) popup() {
	for {
		select {
		case <-d.ctx.Done():
			return
		case m := <-d.popups:
			if d.desktop == nil || !settings.Popup(m.Package) {
				continue
			}
			if err := d.show(m); err != nil {
				log.Printf("notification: %v", err)
			}
		}
	}
}

// notifyAction runs on the session bus goroutine. Work that may take time
// or talk to the phone goes on another goroutine.
func (d *daemon) notifyAction(key, action string) {
	if action == "dismiss" {
		_ = d.send(Message{T: "dismiss", Key: key})
		return
	}
	d.mu.Lock()
	m, ok := d.held[key]
	d.mu.Unlock()
	if action == "default" {
		_ = d.send(Message{T: "open", Key: key})
		go d.runSelf("up")
		return
	}
	if !ok || !strings.HasPrefix(action, "a") {
		return
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(action, "a"))
	if err != nil {
		return
	}
	for _, a := range m.Actions {
		if a.Index != idx {
			continue
		}
		if a.Reply {
			go func() {
				if text := d.promptReply(m); text != "" {
					_ = d.send(Message{T: "action", Key: key, Index: idx, Reply: text})
				}
			}()
		} else {
			_ = d.send(Message{T: "action", Key: key, Index: idx})
		}
		return
	}
}

// promptReply asks for a reply on the laptop. An empty answer means cancelled.
func (d *daemon) promptReply(m Message) string {
	ctx, cancel := context.WithTimeout(d.ctx, 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "zenity", "--entry",
		"--title=Reply to "+m.App, "--text="+m.Title, "--width=460").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// runSelf runs another phone subcommand without holding up the caller.
func (d *daemon) runSelf(args ...string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return
	}
	logPath := filepath.Join(dir, ".local/state/breadpair", "command.log")
	_ = os.MkdirAll(filepath.Dir(logPath), 0o700)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s phone %s\n", time.Now().Format(time.RFC3339), strings.Join(args, " "))
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = f, f
	_ = cmd.Run()
}

func (d *daemon) hold(m Message) {
	if _, ok := d.held[m.Key]; !ok {
		d.order = append(d.order, m.Key)
	}
	d.held[m.Key] = m
	if len(d.order) > maxHeld {
		delete(d.held, d.order[0])
		d.order = d.order[1:]
	}
}

func (d *daemon) forget(key string) {
	delete(d.held, key)
	d.order = slices.DeleteFunc(d.order, func(k string) bool { return k == key })
}

func (d *daemon) readvertise() {
	select {
	case d.advert <- struct{}{}:
	default:
	}
}

// Chunk implements ble.Handler.
func (d *daemon) Chunk(device string, mtu int, data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.peer
	if p == nil {
		s, err := link.New(d.key, link.Laptop)
		if err != nil {
			return err
		}
		ctx, stop := context.WithCancel(d.ctx)
		p = &peer{device: device, session: s, out: make(chan []byte, 64), stop: stop, mtu: mtu}
		d.peer = p
		_ = os.WriteFile(peerFile(), []byte(device), 0o600)
		go d.write(ctx, p)
		// A device that never proves it holds the key must not hold the slot.
		time.AfterFunc(20*time.Second, func() {
			d.mu.Lock()
			stale := d.peer == p && !p.proven
			d.mu.Unlock()
			if stale {
				d.lost(device, "did not authenticate")
			}
		})
	}
	if p.device != device {
		return errors.New("another device holds the link")
	}
	whole, done, err := p.joiner.Add(data)
	if err != nil || !done {
		return err
	}
	greeting := !p.session.Ready()
	plain, err := p.session.Open(whole)
	if err != nil {
		log.Printf("link: %v", err)
		return err
	}
	if greeting {
		p.out <- p.session.Hello()
		return d.sendLocked(Message{T: "hello"})
	}
	var m Message
	if err := json.Unmarshal(plain, &m); err != nil {
		return err
	}
	if !p.proven {
		p.proven = true
		d.status.Connected = true
		log.Print("phone connected")
		d.emit("connected", struct{}{})
		d.readvertise()
	}
	d.handle(m)
	return nil
}

func (d *daemon) handle(m Message) {
	switch m.T {
	case "battery":
		d.status.Level, d.status.Charging = m.Level, m.Charging
		d.emit("battery", map[string]any{"level": m.Level, "charging": m.Charging})
	case "joined":
		log.Printf("direct link: %s", m.Result)
	case "notification":
		if m.Replay {
			m.Replay = false
			old, ok := d.held[m.Key]
			if ok && sameContent(old, m) {
				return
			}
			// After a restart the old popups may still be up, so these are
			// only remembered, not announced again.
			if !d.synced {
				d.hold(m)
				settings.Saw(m.Package, m.App)
				return
			}
		}
		d.hold(m)
		settings.Saw(m.Package, m.App)
		select {
		case d.popups <- m:
		default:
		}
		d.emit("notification", map[string]any{
			"id": m.Key, "app": m.App, "package": m.Package,
			"title": m.Title, "text": m.Text, "quiet": m.Quiet,
			"canOpen": m.HasOpen, "actions": m.Actions,
		})
	case "notification-removed":
		d.remove(m.Key)
	case "notifications-sync":
		d.synced = true
		for _, key := range slices.Clone(d.order) {
			if !slices.Contains(m.Keys, key) {
				d.remove(key)
			}
		}
	}
}

func (d *daemon) remove(key string) {
	d.forget(key)
	d.emit("notification.removed", map[string]any{"id": key})
	if d.desktop != nil {
		d.desktop.Remove(key)
	}
}

// sameContent ignores Quiet, which only says how the phone would alert.
func sameContent(a, b Message) bool {
	a.Quiet, b.Quiet = false, false
	return reflect.DeepEqual(a, b)
}

// Gone implements ble.Handler. It hears about every Bluetooth device.
func (d *daemon) Gone(device string) { d.lost(device, "disconnected") }

func (d *daemon) lost(device, why string) {
	d.mu.Lock()
	p := d.peer
	if p == nil || p.device != device {
		d.mu.Unlock()
		return
	}
	d.peer = nil
	d.status.Connected = false
	d.mu.Unlock()
	p.stop()
	go d.radio.Disconnect(device)
	log.Printf("phone %s", why)
	if p.proven {
		d.emit("disconnected", struct{}{})
	}
	d.readvertise()
}

func (d *daemon) write(ctx context.Context, p *peer) {
	size := 20
	if p.mtu > 23 {
		size = min(p.mtu-3, 244)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-p.out:
			for _, c := range link.Split(msg, size) {
				if err := d.radio.Send(ctx, c); err != nil {
					if ctx.Err() == nil {
						d.lost(p.device, err.Error())
					}
					return
				}
			}
		}
	}
}

func (d *daemon) send(m Message) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.peer == nil || !d.peer.proven {
		return errors.New("the phone is not connected")
	}
	return d.sendLocked(m)
}

func (d *daemon) sendLocked(m Message) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	// A sealed message that is dropped would end the session, so check first.
	if len(d.peer.out) == cap(d.peer.out) {
		return errors.New("too many messages are waiting")
	}
	sealed, err := d.peer.session.Seal(raw)
	if err != nil {
		return err
	}
	d.peer.out <- sealed
	return nil
}

func (d *daemon) serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			var r Request
			if json.NewDecoder(c).Decode(&r) != nil {
				return
			}
			var sendErr error
			if r.Message != nil {
				sendErr = d.send(*r.Message)
			}
			d.mu.Lock()
			s := d.status
			if r.List {
				for _, key := range d.order {
					s.Notifications = append(s.Notifications, d.held[key])
				}
			}
			d.mu.Unlock()
			if sendErr != nil {
				s.Error = sendErr.Error()
			}
			_ = json.NewEncoder(c).Encode(s)
		}()
	}
}

// Ask sends one request to the running daemon.
func Ask(r Request) (Status, error) {
	c, err := net.DialTimeout("unix", Socket(), time.Second)
	if err != nil {
		return Status{}, errors.New("phone daemon is not running")
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if err := json.NewEncoder(c).Encode(r); err != nil {
		return Status{}, err
	}
	var s Status
	if err := json.NewDecoder(c).Decode(&s); err != nil {
		return Status{}, err
	}
	if s.Error != "" {
		return s, errors.New(s.Error)
	}
	return s, nil
}

// WaitConnected blocks until the phone is on the link.
func WaitConnected(ctx context.Context, timeout time.Duration) error {
	for deadline := time.Now().Add(timeout); ; {
		s, err := Ask(Request{})
		if err != nil {
			return err
		}
		if s.Connected {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the phone did not connect over Bluetooth within %s", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
