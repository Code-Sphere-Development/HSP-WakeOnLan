package main

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

// udpListener is a loopback UDP socket collecting datagrams.
func udpListener(t *testing.T) (addr string, got chan []byte) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	got = make(chan []byte, 16)
	go func() {
		buf := make([]byte, 2048)
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			got <- append([]byte(nil), buf[:n]...)
		}
	}()
	return pc.LocalAddr().String(), got
}

func TestSenderWritesThreeMagicPackets(t *testing.T) {
	addr, got := udpListener(t)
	d := deviceSpec{Name: "PC", MAC: "01:23:45:67:89:ab", Broadcast: "255.255.255.255", Port: 9}
	start := time.Now()
	if err := (sender{target: addr}).wake(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el < 200*time.Millisecond {
		t.Errorf("packets were sent within %v, want 100 ms gaps", el)
	}
	mac, _, _ := parseMAC(d.MAC)
	for i := 0; i < 3; i++ {
		select {
		case p := <-got:
			if !bytes.Equal(p, magicPacket(mac)) {
				t.Errorf("packet %d = %x", i, p)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d packets arrived", i)
		}
	}
	select {
	case p := <-got:
		t.Errorf("fourth packet %x", p)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSenderCancelled(t *testing.T) {
	addr, _ := udpListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (sender{target: addr, gap: time.Hour}).wake(ctx, deviceSpec{MAC: "01:23:45:67:89:ab"})
	if err == nil {
		t.Error("cancelled wake succeeded")
	}
}

func TestSenderGapHonoursContext(t *testing.T) {
	addr, _ := udpListener(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := (sender{target: addr, gap: time.Hour}).wake(ctx, deviceSpec{MAC: "01:23:45:67:89:ab"})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

func TestSenderRejectsBadMAC(t *testing.T) {
	if err := (sender{target: "127.0.0.1:9"}).wake(context.Background(), deviceSpec{MAC: "nope"}); err == nil {
		t.Error("bad MAC accepted")
	}
}

// The default target is the configured broadcast address and port.
func TestSenderDefaultTarget(t *testing.T) {
	d := deviceSpec{Broadcast: "192.168.1.255", Port: 7}
	if got := (sender{}).address(d); got != "192.168.1.255:7" {
		t.Errorf("address = %q", got)
	}
	if got := (sender{target: "127.0.0.1:1234"}).address(d); got != "127.0.0.1:1234" {
		t.Errorf("override = %q", got)
	}
}
