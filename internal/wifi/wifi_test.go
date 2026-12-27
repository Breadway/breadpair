package wifi

import "testing"

func TestStateOf(t *testing.T) {
	const out = "eth0:connected\nwlan0:connecting (need authentication)\np2p-dev-wlan0:disconnected"
	if got := stateOf(out, "wlan0"); got != "connecting (need authentication)" {
		t.Fatal(got)
	}
	if got := stateOf(out, "p2p-dev-wlan0"); got != "disconnected" {
		t.Fatal(got)
	}
	if got := stateOf(out, "wlan1"); got != "" {
		t.Fatal(got)
	}
}
