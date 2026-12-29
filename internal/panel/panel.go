// Package panel runs the Rust phone panel. It shows the Slint loading view
// until Go hands over the adb serial over a fifo, then the same window becomes
// the live phone screen.
package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const logName = "panel.log"

type Panel struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	log  *os.File
	fifo *os.File
	path string
	done chan struct{}
	dead bool
}

const binName = "breadpair-panel"

// Path is the panel program: beside the phone binary when they were installed
// together, otherwise in ~/.local/bin.
func Path() string {
	if v := os.Getenv("BREADPAIR_PANEL"); v != "" {
		return v
	}
	if self, err := os.Executable(); err == nil {
		beside := filepath.Join(filepath.Dir(self), binName)
		if _, err := os.Stat(beside); err == nil {
			return beside
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local/bin", binName)
}

// Start opens the loader window. keepOn keeps the phone screen on while it is
// unlocked (a PIN is saved); otherwise the panel turns the screen off after it
// connects.
func Start(dir string, keepOn bool) (*Panel, error) {
	exe := Path()
	if _, err := os.Stat(exe); err != nil {
		return nil, fmt.Errorf("breadpair panel is not installed at %s", exe)
	}
	pipe := filepath.Join(dir, "panel.pipe")
	_ = os.Remove(pipe)
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		return nil, fmt.Errorf("make the panel pipe: %w", err)
	}
	log, err := os.OpenFile(filepath.Join(dir, logName), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	args := []string{"--stay-awake", "--window-title=Phone"}
	if keepOn {
		args = append(args, "--keep-active")
	} else {
		args = append(args, "--turn-screen-off")
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Env = os.Environ()
	add := func(kv string) {
		key := kv[:strings.IndexByte(kv, '=')]
		if os.Getenv(key) == "" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	// The SDL Wayland backend hangs and crashes knead's compositor; X11 through
	// knead's Xwayland has been reliable. Respect a driver the user set already.
	if os.Getenv("DISPLAY") != "" {
		add("SDL_VIDEO_DRIVER=x11")
	}
	add("SDL_APP_ID=breadpair-phone")
	add("SDL_APP_NAME=Phone")
	add("SCRCPY_SERVER_PATH=/usr/share/scrcpy/scrcpy-server")
	cmd.Env = append(cmd.Env, "BREADPAIR_CONTROL="+pipe)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, fmt.Errorf("start the panel: %w", err)
	}
	p := &Panel{cmd: cmd, log: log, path: pipe, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	// Wait for the loader to open the fifo for reading.
	deadline := time.Now().Add(3 * time.Second)
	for {
		f, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			p.fifo = f
			break
		}
		select {
		case <-p.done:
			log.Close()
			return nil, errors.New("the panel exited while opening the loading window")
		default:
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			log.Close()
			return nil, errors.New("the panel did not open the loading window")
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.sendTheme()
	return p, nil
}

func (p *Panel) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// send writes one line to the loader. Safe when p is nil.
func (p *Panel) send(verb, arg string) error {
	if p == nil || p.fifo == nil {
		return errors.New("no loading window")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead {
		return errors.New("the loading window is closed")
	}
	_, err := fmt.Fprintf(p.fifo, "%s %s\n", verb, strings.Join(strings.Fields(arg), " "))
	return err
}

// Step moves the progress list on and says what is happening.
func (p *Panel) Step(n int, text string) {
	_ = p.send("step", strconv.Itoa(n))
	p.Status(text)
}

// Status changes the line under the title.
func (p *Panel) Status(text string) { _ = p.send("status", text) }

// SetSerial lets the panel connect. The loading view stays until Reveal.
func (p *Panel) SetSerial(serial string) error { return p.send("serial", serial) }

// Reveal swaps the loading view for the video once a frame has arrived.
func (p *Panel) Reveal() { _ = p.send("show", "") }

// Done is closed when the window's process exits.
func (p *Panel) Done() <-chan struct{} { return p.done }

// Fail shows the reason in the window for a few seconds, then closes it.
func (p *Panel) Fail(ctx context.Context, err error) {
	if p == nil || err == nil {
		return
	}
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	if p.send("error", msg) == nil {
		select {
		case <-p.done:
		case <-ctx.Done():
		case <-time.After(6 * time.Second):
		}
	}
	p.Close()
}

// LastError is the last error the panel logged, to explain a window that
// closed by itself.
func (p *Panel) LastError() string {
	if p == nil {
		return ""
	}
	return lastError(p.log.Name())
}

// LastError does the same for a panel that another process started.
func LastError(dir string) string { return lastError(filepath.Join(dir, logName)) }

func lastError(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	last := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "ERROR: "); ok {
			last = v
		}
	}
	return last
}

// Close stops the panel process and removes the fifo.
func (p *Panel) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.dead {
		p.mu.Unlock()
		return
	}
	p.dead = true
	f, log, cmd, path := p.fifo, p.log, p.cmd, p.path
	p.mu.Unlock()
	if f != nil {
		f.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(700 * time.Millisecond):
			_ = cmd.Process.Kill()
		}
	}
	if log != nil {
		log.Close()
	}
	_ = os.Remove(path)
}

// sendTheme passes the desktop's pywal colors to the loading view, which has
// its own defaults for when there are none.
func (p *Panel) sendTheme() {
	home, _ := os.UserHomeDir()
	raw, err := os.ReadFile(filepath.Join(home, ".cache/wal/colors.json"))
	if err != nil {
		return
	}
	var wal struct {
		Special struct{ Background, Foreground string }
		Colors  struct{ Color4 string }
	}
	if json.Unmarshal(raw, &wal) == nil {
		_ = p.send("theme", wal.Special.Background+" "+wal.Special.Foreground+" "+wal.Colors.Color4)
	}
}
