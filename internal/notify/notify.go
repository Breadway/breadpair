// Package notify shows the phone's notifications on the desktop and reports
// which ones the user dismissed there.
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

// Desktop maps the phone's notification keys to desktop ids.
type Desktop struct {
	bus     *dbus.Conn
	dismiss func(key string)

	mu   sync.Mutex
	ids  map[string]uint32
	keys map[uint32]string
}

// New connects to the session bus. dismiss is called with the phone's key when
// the user dismisses a notification on the laptop.
func New(dismiss func(key string)) (*Desktop, error) {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("session bus: %w", err)
	}
	if err := bus.AddMatchSignal(dbus.WithMatchInterface(name), dbus.WithMatchMember("NotificationClosed")); err != nil {
		bus.Close()
		return nil, err
	}
	d := &Desktop{bus: bus, dismiss: dismiss, ids: map[string]uint32{}, keys: map[uint32]string{}}
	signals := make(chan *dbus.Signal, 16)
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
		why, _ := s.Body[1].(uint32)
		d.mu.Lock()
		key, ok := d.keys[id]
		if ok {
			delete(d.keys, id)
			delete(d.ids, key)
		}
		d.mu.Unlock()
		if ok && why == dismissedByUser {
			d.dismiss(key)
		}
	}
}

// The body may be read as markup, so the phone's text must not be.
var escape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Show posts or updates one notification.
func (d *Desktop) Show(key, app, title, text string, quiet bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	old := d.ids[key]
	hints := map[string]dbus.Variant{}
	if quiet && old != 0 {
		hints["suppress-sound"] = dbus.MakeVariant(true)
	}
	var id uint32
	err := d.bus.Object(name, path).Call(name+".Notify", 0,
		app, old, "phone", title, escape.Replace(text), []string{}, hints, int32(-1)).Store(&id)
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
