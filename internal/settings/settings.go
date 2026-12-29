// Package settings holds what the user picks in the app: which phone apps pop
// up on the laptop. It also remembers the apps that have sent something, so
// that there is a list to pick from.
package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

type config struct {
	Popups []string `json:"popups"`
}

var mu sync.Mutex

func path(env, fallback, name string) string {
	dir := os.Getenv(env)
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, fallback)
	}
	return filepath.Join(dir, "breadpair", name)
}

// The app reads and writes these two files itself.
func configPath() string { return path("XDG_CONFIG_HOME", ".config", "config.json") }
func appsPath() string   { return path("XDG_STATE_HOME", ".local/state", "apps.json") }

func read(file string, into any) {
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, into)
	}
}

// Popup reports whether notifications from this package show on the laptop.
func Popup(pkg string) bool {
	var c config
	read(configPath(), &c)
	return slices.Contains(c.Popups, pkg)
}

// Saw records an app's name. Failing only leaves it off the list.
func Saw(pkg, label string) {
	if pkg == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	apps := map[string]string{}
	read(appsPath(), &apps)
	if apps[pkg] == label {
		return
	}
	apps[pkg] = label
	raw, err := json.Marshal(apps)
	if err != nil || os.MkdirAll(filepath.Dir(appsPath()), 0o700) != nil {
		return
	}
	tmp := appsPath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, appsPath())
	}
}
