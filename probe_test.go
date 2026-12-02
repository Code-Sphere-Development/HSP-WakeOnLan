package main

import (
	"context"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func tcpListener(t *testing.T) (port int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// closedPort returns a loopback port nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return p
}

func TestProbeOnlineOffline(t *testing.T) {
	var p prober
	open := tcpListener(t)
	if !p.online(context.Background(), deviceSpec{Host: "127.0.0.1", CheckPort: open}) {
		t.Error("open port: offline")
	}
	if p.online(context.Background(), deviceSpec{Host: "127.0.0.1", CheckPort: closedPort(t)}) {
		t.Error("closed port: online")
	}
}

func TestProbeDefaultPorts(t *testing.T) {
	open := tcpListener(t)
	p := prober{ports: []int{closedPort(t), closedPort(t), open}}
	if !p.online(context.Background(), deviceSpec{Host: "127.0.0.1"}) {
		t.Error("one of the default ports answers: offline")
	}
	p = prober{ports: []int{closedPort(t), closedPort(t)}}
	if p.online(context.Background(), deviceSpec{Host: "127.0.0.1"}) {
		t.Error("no default port answers: online")
	}
	// A configured check port replaces the default list.
	p = prober{ports: []int{open}}
	if p.online(context.Background(), deviceSpec{Host: "127.0.0.1", CheckPort: closedPort(t)}) {
		t.Error("check port closed but default port open: online")
	}
	if len(defaultCheckPorts) != 4 || defaultCheckPorts[0] != 22 || defaultCheckPorts[1] != 445 ||
		defaultCheckPorts[2] != 3389 || defaultCheckPorts[3] != 80 {
		t.Errorf("default ports = %v", defaultCheckPorts)
	}
}

func TestProbeTimeoutAndConcurrency(t *testing.T) {
	var cur, peak atomic.Int32
	p := prober{
		timeout: 50 * time.Millisecond,
		ports:   []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			n := cur.Add(1)
			defer cur.Add(-1)
			for {
				old := peak.Load()
				if n <= old || peak.CompareAndSwap(old, n) {
					break
				}
			}
			<-ctx.Done() // a host that never answers
			return nil, ctx.Err()
		},
	}
	start := time.Now()
	if p.online(context.Background(), deviceSpec{Host: "10.255.255.1"}) {
		t.Error("silent host online")
	}
	if peak.Load() > probeConcurrency {
		t.Errorf("%d simultaneous attempts, limit %d", peak.Load(), probeConcurrency)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("took %v", el)
	}
}

func TestProbeCancelled(t *testing.T) {
	p := prober{timeout: time.Hour, dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool)
	go func() { done <- p.online(ctx, deviceSpec{Host: "h", CheckPort: 22}) }()
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Error("cancelled probe online")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("probe ignores cancellation")
	}
}

func TestProbeAddress(t *testing.T) {
	var got string
	p := prober{dial: func(_ context.Context, network, addr string) (net.Conn, error) {
		got = network + " " + addr
		return nil, net.ErrClosed
	}}
	p.online(context.Background(), deviceSpec{Host: "fe80::1", CheckPort: 22})
	if want := "tcp [fe80::1]:" + strconv.Itoa(22); got != want {
		t.Errorf("dialled %q, want %q", got, want)
	}
}
