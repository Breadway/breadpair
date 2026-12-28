package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Lock keeps two commands from changing the Wi-Fi at once. The second would
// tear down the first one's link. The kernel releases it if the process dies.
func Lock(dir string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another 'phone up' or 'phone down' is still running")
		}
		return nil, err
	}
	if err := f.Truncate(0); err == nil {
		fmt.Fprint(f, os.Getpid())
	}
	return func() { f.Close() }, nil
}

// Holder is the process that last took the lock, or 0.
func Holder(dir string) int {
	raw, err := os.ReadFile(filepath.Join(dir, "lock"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	return pid
}
