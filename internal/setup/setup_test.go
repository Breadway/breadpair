package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderSudoers(t *testing.T) {
	body := renderSudoers("/home/u/.config/breadpair/breadpair-helper", "/home/u/.config/breadpair/sudoers.d-breadpair", "u")
	for _, want := range []string{
		"sudo install -Dm755 /home/u/.config/breadpair/breadpair-helper /usr/local/libexec/breadpair-helper",
		"sudo install -m 440 /home/u/.config/breadpair/sudoers.d-breadpair /etc/sudoers.d/breadpair",
		"\nu ALL=(root) NOPASSWD: /usr/local/libexec/breadpair-helper\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
}

func TestPackaged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "breadpair.service")
	if err := os.WriteFile(path, []byte("[Service]\nExecStart=/usr/local/bin/phone daemon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !packaged("/usr/local/bin/phone", []string{path}) {
		t.Fatal("missed the packaged service")
	}
	if packaged("/home/me/phone", []string{path}) || packaged("/usr/local/bin/phone", nil) {
		t.Fatal("took a source build for a package")
	}
}
