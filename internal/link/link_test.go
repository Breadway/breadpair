package link

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func pair(t *testing.T, laptopKey, phoneKey []byte) (*Session, *Session) {
	t.Helper()
	l, err := New(laptopKey, Laptop)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(phoneKey, Phone)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Open(l.Hello()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Open(p.Hello()); err != nil {
		t.Fatal(err)
	}
	return l, p
}

func testKey() []byte {
	key := make([]byte, KeySize)
	for i := range key {
		key[i] = byte(i)
	}
	return key
}

func TestBothDirections(t *testing.T) {
	l, p := pair(t, testKey(), testKey())
	for _, text := range []string{"one", "", "three"} {
		for _, d := range [][2]*Session{{l, p}, {p, l}} {
			msg, err := d[0].Seal([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			got, err := d[1].Open(msg)
			if err != nil || string(got) != text {
				t.Fatalf("got %q, %v", got, err)
			}
		}
	}
}

func TestRejects(t *testing.T) {
	other := testKey()
	other[0] ^= 1
	l, p := pair(t, testKey(), other)
	msg, _ := l.Seal([]byte("secret"))
	if _, err := p.Open(msg); err == nil {
		t.Fatal("a different key opened the message")
	}

	l, p = pair(t, testKey(), testKey())
	msg, _ = l.Seal([]byte("secret"))
	bad := bytes.Clone(msg)
	bad[len(bad)-1] ^= 1
	if _, err := p.Open(bad); err == nil {
		t.Fatal("a changed message opened")
	}
	if _, err := p.Open(msg); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Open(msg); err == nil {
		t.Fatal("a replayed message opened")
	}
	if _, err := l.Open(msg); err == nil {
		t.Fatal("a reflected message opened")
	}
	if _, err := p.Open(l.Hello()); err == nil {
		t.Fatal("a second hello was accepted")
	}

	fresh, _ := New(testKey(), Laptop)
	if _, err := fresh.Seal([]byte("x")); err == nil {
		t.Fatal("sealed before the hello")
	}
}

func TestChunks(t *testing.T) {
	for _, n := range []int{0, 1, 179, 180, 40000} {
		in := bytes.Repeat([]byte{7}, n)
		var j Joiner
		var got []byte
		done := false
		for _, c := range Split(in, 180) {
			if len(c) > 180 || done {
				t.Fatalf("bad chunk of %d for %d bytes", len(c), n)
			}
			var err error
			if got, done, err = j.Add(c); err != nil {
				t.Fatal(err)
			}
		}
		if !done || !bytes.Equal(got, in) {
			t.Fatalf("%d bytes did not survive", n)
		}
	}
	chunks := Split(make([]byte, 1000), 180)
	var j Joiner
	if _, _, err := j.Add(chunks[0]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := j.Add(chunks[2]); err == nil {
		t.Fatal("a missing chunk was accepted")
	}
}

// Vector is compared with LinkCheck.java so the two halves cannot drift.
func TestVector(t *testing.T) {
	var ln, pn [nonceSize]byte
	for i := range ln {
		ln[i], pn[i] = 0x11, 0x22
	}
	l, _ := newSession(testKey(), Laptop, ln)
	p, _ := newSession(testKey(), Phone, pn)
	if _, err := l.Open(p.Hello()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Open(l.Hello()); err != nil {
		t.Fatal(err)
	}
	a, _ := l.Seal([]byte("from laptop"))
	b, _ := p.Seal([]byte("from phone"))
	t.Logf("VECTOR %s %s", hex.EncodeToString(a), hex.EncodeToString(b))
}
