// Package statuswin shows a small "Phone" window while breadpair connects.
// It uses zenity, which is already needed for notification replies, and gives
// the user something in the side panel before scrcpy is ready.
package statuswin

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Window is the running status dialog. A nil Window is safe to use.
type Window struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	done   chan struct{}
	closed bool
}

// Start opens the status window. If zenity is missing it returns nil and
// everything else still works.
func Start(text string) *Window {
	path, err := exec.LookPath("zenity")
	if err != nil {
		return nil
	}
	cmd := exec.Command(path, "--progress", "--pulsate", "--auto-close", "--no-cancel",
		"--title=Phone", "--width=440", "--text="+text)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	cmd.Stdout = nil
	cmd.Stderr = nil
	// Its own session so signals to the terminal do not close it early.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil
	}
	w := &Window{cmd: cmd, stdin: stdin, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(w.done)
	}()
	return w
}

// Update changes the message shown in the window.
func (w *Window) Update(text string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	// Zenity's progress dialog takes a line starting with # as its new label.
	_, _ = fmt.Fprintln(w.stdin, "# "+strings.ReplaceAll(text, "\n", " "))
}

// Close takes the status window away. It is safe to call more than once.
func (w *Window) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	stdin := w.stdin
	cmd := w.cmd
	done := w.done
	w.mu.Unlock()
	_ = stdin.Close()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			_ = cmd.Process.Kill()
		}
	}
}

// Fail puts the error in the window and leaves it up briefly so it can be
// read when the command came from a key. If the window is already gone, it
// opens an error dialog instead.
func (w *Window) Fail(err error) {
	if err == nil {
		w.Close()
		return
	}
	msg := strings.Join(strings.Fields(err.Error()), " ")
	if len(msg) > 700 {
		msg = msg[:700] + "..."
	}
	if w == nil {
		return
	}
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if !closed {
		w.Update("Couldn't connect: " + msg)
		time.Sleep(4 * time.Second)
		w.Close()
		return
	}
	// The window was already closed for scrcpy; show the error on its own.
	if path, lookErr := exec.LookPath("zenity"); lookErr == nil {
		cmd := exec.Command(path, "--error", "--title=Phone", "--width=440", "--text="+msg)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		_ = cmd.Start()
		go func() { _ = cmd.Wait() }()
	} else {
		_ = os.Stderr.Sync()
	}
}
