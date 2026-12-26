// Package daemon holds the Bluetooth link to the phone. It mirrors
// notifications, publishes bread.phone.* events, and lets the `phone` commands
// send messages over a local socket.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"breadway.dev/breadpair/internal/ble"
	"breadway.dev/breadpair/internal/bread"
	"breadway.dev/breadpair/internal/link"
	"breadway.dev/breadpair/internal/notify"
)

// Message is what crosses the link. T names it; the other fields depend on it.
type Message struct {
	T          string `json:"t"`
	SSID       string `json:"ssid,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
	Result     string `json:"result,omitempty"`
	Level      int    `json:"level,omitempty"`
	Charging   bool   `json:"charging,omitempty"`
	Key        string `json:"key,omitempty"`
	Package    string `json:"package,omitempty"`
	App        string `json:"app,omitempty"`
	Title      string `json:"title,omitempty"`
	Text       string `json:"text,omitempty"`
	Quiet      bool   `json:"quiet,omitempty"`
}

// Status is the reply to every request on the local socket.
type Status struct {
	Connected bool   `json:"connected"`
	Level     int    `json:"level"`
	Charging  bool   `json:"charging"`
	Error     string `json:"error,omitempty"`
}

// Request sends Message to the phone when it is set.
type Request struct {
	Message *Message `json:"message,omitempty"`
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

type daemon struct {
	ctx     context.Context
	key     []byte
	radio   *ble.Peripheral
	desktop *notify.Desktop
	advert  chan struct{}

	mu     sync.Mutex
	peer   *peer
	status Status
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
	d := &daemon{ctx: ctx, key: key, advert: make(chan struct{}, 1)}
	desktop, err := notify.New(func(k string) { d.send(Message{T: "dismiss", Key: k}) })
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
		go bread.Emit("connected", struct{}{})
		d.readvertise()
	}
	d.handle(m)
	return nil
}

func (d *daemon) handle(m Message) {
	switch m.T {
	case "battery":
		d.status.Level, d.status.Charging = m.Level, m.Charging
		go bread.Emit("battery", map[string]any{"level": m.Level, "charging": m.Charging})
	case "joined":
		log.Printf("direct link: %s", m.Result)
	case "notification":
		// The text stays off the event bus and out of the log.
		go bread.Emit("notification", map[string]any{"app": m.App, "package": m.Package})
		if d.desktop != nil {
			if err := d.desktop.Show(m.Key, m.App, m.Title, m.Text, m.Quiet); err != nil {
				log.Printf("show notification: %v", err)
			}
		}
	case "notification-removed":
		if d.desktop != nil {
			d.desktop.Remove(m.Key)
		}
	}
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
		go bread.Emit("disconnected", struct{}{})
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
		case <-time.After(300 * time.Millisecond):
		}
	}
}
