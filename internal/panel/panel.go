// Package panel runs the patched scrcpy window. It shows the Slint loading
// view until Go hands over the adb serial over a fifo, then the same window
// becomes the live phone screen.
package panel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Panel struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	log   *os.File
	fifo  *os.File
	path  string
	done  chan struct{}
	dead  bool
	alive bool
}

func libDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local/lib/breadpair")
}

// Start opens the loader window. keepOn keeps the phone screen on while it is
// unlocked (a PIN is saved); otherwise scrcpy turns the screen off after it
// connects.
func Start(dir string, keepOn bool) (*Panel, error) {
	exe := filepath.Join(libDir(), "scrcpy")
	if v := os.Getenv("BREADPAIR_SCRCPY"); v != "" {
		exe = v
	}
	if _, err := os.Stat(exe); err != nil {
		return nil, fmt.Errorf("patched scrcpy is not installed at %s", exe)
	}
	pipe := filepath.Join(dir, "panel.pipe")
	_ = os.Remove(pipe)
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		return nil, fmt.Errorf("make the panel pipe: %w", err)
	}
	log, err := os.OpenFile(filepath.Join(dir, "scrcpy.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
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
	add("SDL_VIDEO_DRIVER=wayland,x11")
	add("SDL_APP_ID=breadpair-phone")
	add("SDL_APP_NAME=Phone")
	add("SCRCPY_SERVER_PATH=/usr/share/scrcpy/scrcpy-server")
	cmd.Env = append(cmd.Env,
		"BREADPAIR_CONTROL="+pipe,
		"BREADPAIR_PANEL_LIB="+filepath.Join(libDir(), "libbreadpair_panel.so"),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, fmt.Errorf("start scrcpy: %w", err)
	}
	p := &Panel{cmd: cmd, log: log, path: pipe, done: make(chan struct{}), alive: true}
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
			return nil, errors.New("scrcpy exited while opening the loading window")
		default:
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			log.Close()
			return nil, errors.New("scrcpy did not open the loading window")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return p, nil
}

func (p *Panel) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *Panel) Alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// Update changes the status text in the loading screen. Safe when p is nil.
func (p *Panel) Update(text string) {
	if p == nil || p.fifo == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead {
		return
	}
	clean := strings.Join(strings.Fields(text), " ")
	_, _ = fmt.Fprintf(p.fifo, "status %s\n", clean)
}

// SetSerial lets scrcpy connect and replace the loading view with video.
func (p *Panel) SetSerial(serial string) error {
	if p == nil || p.fifo == nil {
		return errors.New("no loading window")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err := fmt.Fprintf(p.fifo, "serial %s\n", serial)
	return err
}

// Fail shows the reason in the loading window for a few seconds, then closes it.
func (p *Panel) Fail(err error) {
	if p == nil || err == nil {
		return
	}
	msg := strings.Join(strings.Fields(err.Error()), " ")
	if len(msg) > 600 {
		msg = msg[:600] + "..."
	}
	p.Update("Couldn't connect: " + msg)
	time.Sleep(4 * time.Second)
	p.Close()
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

// RunWatch ends the session when the patched scrcpy process closes its window.
func WatchPID(ctx context.Context, pid int) {
	for {
		name, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		if err != nil || strings.TrimSpace(string(name)) != "scrcpy" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}
