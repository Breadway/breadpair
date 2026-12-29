package helper

import "testing"

func TestValidateAcceptsKnownActions(t *testing.T) {
	ok := [][]string{
		{"check"},
		{"managed", "wlan0", "no"},
		{"wifi-connect", "wlan0", "NetComm 4887_5G"},
		{"addr-set", "wlan0", "192.168.1.20/24"},
		{"addr-set", "p2p-wlan0-0", "192.168.49.1/24"},
		{"addr-flush", "wlan0"},
		{"link-up", "p2p-wlan0-0"},
		{"route-set-default", "wlan0", "192.168.1.1", "600"},
		{"route-del-default", "wlan0", "192.168.1.1"},
		{"ufw-allow", "p2p-wlan0-0"},
		{"ufw-remove", "p2p-wlan0-0"},
		{"dhcp-start", "p2p-wlan0-0"},
		{"stop-dhcp", "1234"},
		{"dhcp4", "wlan0"},
		{"nm-profiles"},
		{"supplicant-start", "wlan0"},
		{"stop-supplicant", "1234"},
		{"wpa-cli", "wlan0", "ping"},
		{"wpa-cli", "wlan0", "status"},
		{"wpa-cli", "wlan0", "remove_network", "all"},
		{"wpa-cli", "wlan0", "add_network"},
		{"wpa-cli", "wlan0", "set_network", "0", "ssid", `"Home 5G"`},
		{"wpa-cli", "wlan0", "set_network", "0", "psk", `"a-secret-key"`},
		{"wpa-cli", "wlan0", "set_network", "0", "scan_ssid", "1"},
		{"wpa-cli", "wlan0", "set_network", "0", "scan_freq", "5180"},
		{"wpa-cli", "wlan0", "select_network", "0"},
		{"wpa-cli", "p2p-dev-wlan0", "p2p_group_add", "freq=5180"},
		{"wpa-cli", "p2p-wlan0-0", "status"},
		{"wpa-cli", "p2p-wlan0-0", "p2p_get_passphrase"},
		{"wpa-cli", "p2p-dev-wlan0", "p2p_group_remove", "p2p-wlan0-0"},
	}
	for _, args := range ok {
		if err := validate(args[0], args[1:]); err != nil {
			t.Errorf("%v rejected: %v", args, err)
		}
	}
}

func TestValidateRejectsBadActions(t *testing.T) {
	bad := [][]string{
		{},
		{"unknown"},
		{"check", "extra"},
		{"managed", "eth0", "no"},
		{"managed", "wlan0", "maybe"},
		{"managed", "wlan0; rm -rf /", "no"},
		{"wifi-connect", "wlan0", "-x"},
		{"wifi-connect", "wlan0", "line\nbreak"},
		{"addr-set", "eth0", "10.0.0.5/24"},
		{"addr-set", "wlan0", "not-a-cidr"},
		{"addr-set", "wlan0", "10.0.0.5/24 extra"},
		{"link-up", "eth0"},
		{"link-up", "p2p-wlan0-x"},
		{"route-set-default", "wlan0", "10.0.0.1", "1"},
		{"route-set-default", "wlan0", "not-ip", "600"},
		{"ufw-allow", "eth0"},
		{"dhcp-start", "wlan0"},
		{"stop-dhcp", "1"},
		{"stop-dhcp", "abc"},
		{"supplicant-start", "eth0"},
		{"wpa-cli", "wlan0"},
		{"wpa-cli", "eth0", "status"},
		{"wpa-cli", "wlan0", "save_config"},
		{"wpa-cli", "wlan0", "set", "ssid", "x"},
		{"wpa-cli", "wlan0", "set_network", "0", "password", `"x"`},
		{"wpa-cli", "wlan0", "set_network", "0", "ssid", "unquoted"},
		{"wpa-cli", "wlan0", "set_network", "0", "scan_freq", "1"},
		{"wpa-cli", "wlan0", "select_network", "all"},
		{"wpa-cli", "p2p-dev-wlan0", "p2p_group_add", "freq=1"},
		{"wpa-cli", "p2p-dev-wlan0", "p2p_group_add", "ssid=x"},
		{"wpa-cli", "p2p-dev-wlan0", "p2p_group_remove", "wlan0"},
		{"wpa-cli", "wlan0", "status", "extra"},
	}
	for _, args := range bad {
		if len(args) == 0 {
			continue
		}
		if err := validate(args[0], args[1:]); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
