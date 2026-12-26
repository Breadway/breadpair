// Package bread publishes events to breadd. Everything is best effort: with no
// daemon running, Emit does nothing.
package bread

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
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
