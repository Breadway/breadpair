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

func TestParseLink(t *testing.T) {
	ssid, freq := parseLink("Connected to aa:bb (on wlan0)\n\tSSID: Home 5G\n\tfreq: 5180.0\n")
	if ssid != "Home 5G" || freq != 5180 {
		t.Fatal(ssid, freq)
	}
}

func TestParseProfiles(t *testing.T) {
	got := parseProfiles("[connection]\nid=a\n[wifi]\nssid=A\n[wifi-security]\nkey-mgmt=wpa-psk\npsk=one\n" +
		"[connection]\nid=open\n[wifi]\nssid=B\n")
	if !slices.Equal(got, []SavedNetwork{{SSID: "A", PSK: "one"}}) {
		t.Fatal(got)
	}
}
