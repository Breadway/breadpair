package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPopupAndSaw(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	if Popup("chat") {
		t.Fatal("showed an app nobody picked")
	}
	Saw("chat", "Chat")
	raw, err := os.ReadFile(filepath.Join(dir, "breadpair/apps.json"))
	if err != nil || string(raw) != `{"chat":"Chat"}` {
		t.Fatal(string(raw), err)
	}
	if err := os.WriteFile(filepath.Join(dir, "breadpair/config.json"), []byte(`{"popups":["chat"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !Popup("chat") || Popup("mail") {
		t.Fatal("did not follow the picked list")
	}
}
