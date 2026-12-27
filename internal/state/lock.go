package state

import (
	"errors"
	"os"
	"path/filepath"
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
	return func() { f.Close() }, nil
}
