package unlock

import "testing"

func TestCheck(t *testing.T) {
	for _, ok := range []string{"0000", "123456", "12345678901234567"} {
		if err := Check(ok); err != nil {
			t.Fatal(ok, err)
		}
	}
	for _, bad := range []string{"", "123", "12 34", "12a4", "1234;reboot", "123456789012345678"} {
		if Check(bad) == nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
}

func TestIsLocked(t *testing.T) {
	const other = " User \"Work\" (id=10, flags=0x0): trustState=UNTRUSTED, deviceLocked=1\n"
	const line = " User \"Me\" (id=0, flags=0x4c13) (current): trustState=UNTRUSTED, trustManaged=0, deviceLocked="
	if is, err := isLocked(other + line + "1, x=0"); err != nil || !is {
		t.Fatal(is, err)
	}
	if is, err := isLocked(other + line + "0, x=0"); err != nil || is {
		t.Fatal(is, err)
	}
	if _, err := isLocked(other); err == nil {
		t.Fatal("guessed without the current user")
	}
}

func TestPadShowing(t *testing.T) {
	if padShowing("  mBouncerVisible=false\n isPrimaryBouncerShowingOrWillBeShowing=false") {
		t.Fatal("saw a pad that is hidden")
	}
	if !padShowing("  mBouncerVisible=true") {
		t.Fatal("missed the pad")
	}
}
