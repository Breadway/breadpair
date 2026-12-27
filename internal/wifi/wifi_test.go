package wifi

import (
	"slices"
	"testing"
)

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

func TestGroupFrequencies(t *testing.T) {
	if got := groupFrequencies(0); !slices.Equal(got, frequencies) {
		t.Fatal(got)
	}
	if got := groupFrequencies(2447); got[0] != 2447 || len(got) != len(frequencies)+1 {
		t.Fatal(got)
	}
	if got := groupFrequencies(5180); got[0] != 5180 || len(got) != len(frequencies) {
		t.Fatal(got)
	}
}
