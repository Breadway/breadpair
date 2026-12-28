// Package bread publishes events to breadd and receives commands from it.
// Everything is best effort: with no daemon running, Emit does nothing and
// Commands keeps trying to connect.
package bread

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const app = "phone"

// Socket is breadd's default socket path.
func Socket() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, "bread", "breadd.sock")
}

// Emit publishes bread.phone.<name>.
func Emit(name string, data any) { emit(Socket(), name, data) }

func emit(socket, name string, data any) {
	event := "bread." + app + "." + name
	params := map[string]any{"event": event, "kind": event, "source": app, "data": data}
	if call(socket, params) {
		return
	}
	// A breadd that predates the phone app id refuses the source, but accepts
	// the same event without one.
	delete(params, "source")
	delete(params, "kind")
	call(socket, params)
}

func call(socket string, params map[string]any) bool {
	conn, err := net.DialTimeout("unix", socket, 200*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if json.NewEncoder(conn).Encode(map[string]any{"id": "0", "method": "emit", "params": params}) != nil {
		return false
	}
	var reply struct {
		Error any `json:"error"`
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	return err == nil && json.Unmarshal(line, &reply) == nil && reply.Error == nil
}

// Commands calls fn for every bread.command.phone.<verb> until ctx ends.
func Commands(ctx context.Context, fn func(verb string, data json.RawMessage)) {
	commands(ctx, Socket(), fn)
}

func commands(ctx context.Context, socket string, fn func(string, json.RawMessage)) {
	for ctx.Err() == nil {
		listen(ctx, socket, fn)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func listen(ctx context.Context, socket string, fn func(string, json.RawMessage)) {
	const prefix = "bread.command." + app + "."
	conn, err := net.DialTimeout("unix", socket, 200*time.Millisecond)
	if err != nil {
		return
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	err = json.NewEncoder(conn).Encode(map[string]any{
		"id": "0", "method": "events.subscribe", "params": map[string]any{"filter": prefix + "**"},
	})
	if err != nil {
		return
	}
	// The first reply is the acknowledgement, which has no event name.
	for in := json.NewDecoder(conn); ; {
		var e struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if in.Decode(&e) != nil {
			return
		}
		if verb, ok := strings.CutPrefix(e.Event, prefix); ok {
			fn(verb, e.Data)
		}
	}
}
