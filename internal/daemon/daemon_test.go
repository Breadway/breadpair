package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// The daemon records app names; tests must not write to the user's own list.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "breadpair-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_STATE_HOME", dir)
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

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

func TestReplayAfterReconnect(t *testing.T) {
	d := &daemon{held: map[string]Message{}, events: make(chan event, 8)}
	seen := Message{T: "notification", Key: "a", Title: "Sam", Text: "hi"}

	// Just started: what the phone already has is remembered silently.
	replay := seen
	replay.Replay = true
	d.handle(replay)
	d.handle(Message{T: "notifications-sync", Keys: []string{"a"}})
	if len(d.events) != 0 || len(d.held) != 1 {
		t.Fatalf("events %d, held %d", len(d.events), len(d.held))
	}

	// Reconnected: unchanged is ignored, a missed one is announced, and one
	// that is gone is removed.
	d.handle(replay)
	missed := Message{T: "notification", Key: "b", Title: "Kim", Replay: true}
	d.handle(missed)
	d.handle(Message{T: "notifications-sync", Keys: []string{"b"}})
	var names []string
	for len(d.events) > 0 {
		names = append(names, (<-d.events).name)
	}
	if len(names) != 2 || names[0] != "notification" || names[1] != "notification.removed" {
		t.Fatalf("events %v", names)
	}
	if _, ok := d.held["a"]; ok {
		t.Fatal("stale notification is still held")
	}
}

func TestFirstActionKeepsItsIndex(t *testing.T) {
	raw, err := json.Marshal(Message{T: "action", Key: "k", Index: 0})
	if err != nil || !strings.Contains(string(raw), `"index":0`) {
		t.Fatal(string(raw), err)
	}
}
