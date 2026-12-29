package setup

import (
	"bytes"
	_ "embed"
	"os"
	"path/filepath"
)

//go:embed breadpair.svg
var icon []byte

// InstallIcon puts the app's icon where the desktop looks for it. A package
// cannot carry an icon, so the service does this each time it starts.
func InstallIcon() error {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, ".local/share")
	}
	path := filepath.Join(dir, "icons/hicolor/scalable/apps/breadpair.svg")
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, icon) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, icon, 0o644)
}
