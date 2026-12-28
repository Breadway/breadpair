// Package notify shows the phone's notifications on the desktop and reports
// clicks, actions and dismissals back to the daemon.
package notify

import (
	"fmt"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	name = "org.freedesktop.Notifications"
	path = dbus.ObjectPath("/org/freedesktop/Notifications")

	dismissedByUser = 2
)

// Action is one button on a notification. Index is the phone's own action
// index, which the desktop action key is built from.
type Action struct {
	Index int
	Title string
	Reply bool
}

// Desktop maps the phone's notification keys to desktop ids.
type Desktop struct {
	bus *dbus.Conn
	on  func(key, action string)

	mu   sync.Mutex
	ids  map[string]uint32
	keys map[uint32]string
}

// New connects to the session bus. on is called with the phone's key and
// either "dismiss" or the desktop action key ("default", "a2").
func New(on func(key, action string)) (*Desktop, error) {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("session bus: %w", err)
	}
	for _, member := range []string{"NotificationClosed", "ActionInvoked"} {
		if err := bus.AddMatchSignal(dbus.WithMatchInterface(name), dbus.WithMatchMember(member)); err != nil {
			bus.Close()
			return nil, err
		}
	}
	d := &Desktop{bus: bus, on: on, ids: map[string]uint32{}, keys: map[uint32]string{}}
	signals := make(chan *dbus.Signal, 32)
	bus.Signal(signals)
	go d.watch(signals)
	return d, nil
}

func (d *Desktop) watch(signals <-chan *dbus.Signal) {
	for s := range signals {
		if len(s.Body) != 2 {
			continue
		}
		id, _ := s.Body[0].(uint32)
		d.mu.Lock()
		key, ok := d.keys[id]
		d.mu.Unlock()
		if !ok {
			continue
		}
		switch s.Name {
		case name + ".ActionInvoked":
			action, _ := s.Body[1].(string)
			d.on(key, action)
		case name + ".NotificationClosed":
			why, _ := s.Body[1].(uint32)
			d.forget(id, key)
			if why == dismissedByUser {
				d.on(key, "dismiss")
			}
		}
	}
}

func (d *Desktop) forget(id uint32, key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.keys, id)
	if d.ids[key] == id {
		delete(d.ids, key)
	}
}

// The body may be read as markup, so the phone's text must not be.
var escape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Show posts or updates one notification.
func (d *Desktop) Show(key, app, title, text string, quiet, hasOpen bool, actions []Action) error {
	flat := []string{}
	if hasOpen {
		flat = append(flat, "default", "Open")
	}
	for _, a := range actions {
		label := a.Title
		if a.Reply {
			label = "Reply"
		}
		flat = append(flat, fmt.Sprintf("a%d", a.Index), label)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	old := d.ids[key]
	hints := map[string]dbus.Variant{}
	if quiet && old != 0 {
		hints["suppress-sound"] = dbus.MakeVariant(true)
	}
	var id uint32
	err := d.bus.Object(name, path).Call(name+".Notify", 0,
		app, old, "phone", title, escape.Replace(text), flat, hints, int32(-1)).Store(&id)
	if err != nil {
		return err
	}
	delete(d.keys, old)
	d.ids[key], d.keys[id] = id, key
	return nil
}

// Remove closes a notification that went away on the phone.
func (d *Desktop) Remove(key string) {
	d.mu.Lock()
	id, ok := d.ids[key]
	delete(d.ids, key)
	delete(d.keys, id)
	d.mu.Unlock()
	if ok {
		d.bus.Object(name, path).Call(name+".CloseNotification", 0, id)
	}
}
