package ble

import (
	"context"
	"os"
	"testing"
	"time"
)

type ignore struct{}

func (ignore) Chunk(string, int, []byte) error { return nil }
func (ignore) Gone(string)                     {}

// TestLiveAdvertise needs a real adapter: BREADPAIR_LIVE=hci0 go test ./internal/ble
func TestLiveAdvertise(t *testing.T) {
	adapter := os.Getenv("BREADPAIR_LIVE")
	if adapter == "" {
		t.Skip("BREADPAIR_LIVE is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Serve(ctx, adapter, ignore{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for range 2 {
		if err := p.Advertise(ctx, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		if err := p.Advertise(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
}
