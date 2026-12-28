package daemon

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestNotificationIsOnlyAnEvent(t *testing.T) {
	d := &daemon{held: map[string]Message{}, events: make(chan event, 8)}
	d.handle(Message{T: "notification", Key: "k", App: "Chat", Package: "c", Title: "Sam", Text: "hi", Quiet: true})
	e := <-d.events
	raw, _ := json.Marshal(e.data)
	const want = `{"actions":null,"app":"Chat","canOpen":false,"id":"k","package":"c","quiet":true,"text":"hi","title":"Sam"}`
	if e.name != "notification" || string(raw) != want {
		t.Fatalf("%s %s", e.name, raw)
	}
	d.command("show", json.RawMessage(`{"id":"other"}`))
	if e := <-d.events; e.name != "show.failed" {
		t.Fatal(e.name)
	}
	d.handle(Message{T: "notification-removed", Key: "k"})
	if e := <-d.events; e.name != "notification.removed" || len(d.held) != 0 || len(d.order) != 0 {
		t.Fatalf("%s, still holding %d", e.name, len(d.held))
	}
}

func TestHeldIsBounded(t *testing.T) {
	d := &daemon{held: map[string]Message{}}
	for i := range maxHeld + 50 {
		d.hold(Message{Key: fmt.Sprint(i)})
	}
	if _, ok := d.held["0"]; ok || len(d.held) != maxHeld || len(d.order) != maxHeld {
		t.Fatalf("holding %d", len(d.held))
	}
}
