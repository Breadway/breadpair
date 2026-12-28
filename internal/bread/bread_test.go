package bread

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEmitFallsBackWithoutSource(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 2)
	go func() {
		for range 2 {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			got <- line
			if strings.Contains(line, `"source"`) {
				fmt.Fprintln(c, `{"id":"0","error":"source 'phone' is not externally injectable"}`)
			} else {
				fmt.Fprintln(c, `{"id":"0","result":{"emitted":true}}`)
			}
			c.Close()
		}
	}()
	emit(socket, "battery", map[string]int{"level": 5})
	if first := <-got; !strings.Contains(first, `"source":"phone"`) {
		t.Fatal(first)
	}
	if second := <-got; strings.Contains(second, `"source"`) || !strings.Contains(second, "bread.phone.battery") {
		t.Fatal(second)
	}
}

func TestCommands(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = bufio.NewReader(c).ReadString('\n')
		fmt.Fprintln(c, `{"id":"0","result":{"subscribed":true}}`)
		fmt.Fprintln(c, `{"event":"bread.command.phone.show","data":{"id":"a"}}`)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 1)
	go commands(ctx, socket, func(verb string, data json.RawMessage) { got <- verb + string(data) })
	select {
	case s := <-got:
		if s != `show{"id":"a"}` {
			t.Fatal(s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no command arrived")
	}
}
