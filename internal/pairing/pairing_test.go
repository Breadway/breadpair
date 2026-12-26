package pairing

import "testing"

func TestUSBSerial(t *testing.T) {
	const usb = "0020135\tdevice usb:5-1 product:Galaga model:A001\n"
	const net = "192.168.1.110:38361 offline transport_id:4\nadb-1._adb-tls-connect._tcp device product:Galaga\n"
	if got, err := usbSerial("List of devices attached\n" + net + usb); err != nil || got != "0020135" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := usbSerial(net); err == nil {
		t.Fatal("a network device was taken for USB")
	}
	if _, err := usbSerial(usb + usb); err == nil {
		t.Fatal("two phones were accepted")
	}
}
