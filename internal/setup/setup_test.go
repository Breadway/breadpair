package setup

import (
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
