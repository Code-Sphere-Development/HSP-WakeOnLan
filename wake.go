package main

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"
)

const (
	wakePackets = 3
	wakeGap     = 100 * time.Millisecond
	wakeTimeout = 5 * time.Second // deadline of one wake: dial, writes and gaps
)

// sender sends magic packets. It only ever talks UDP to the configured
// broadcast (or unicast) IPv4 address on the configured port 7 or 9.
type sender struct {
	gap time.Duration // pause between packets, 0: wakeGap
	// target replaces the destination address; tests aim at a loopback
	// listener. Never set in production.
	target string
}

// address is where the packets go: the configured broadcast address and port.
func (s sender) address(d deviceSpec) string {
	if s.target != "" {
		return s.target
	}
	return net.JoinHostPort(d.Broadcast, strconv.Itoa(d.Port))
}

func (s sender) wake(ctx context.Context, d deviceSpec) error {
	mac, _, err := parseMAC(d.MAC)
	if err != nil {
		return err
	}
	addr := s.address(d)
	gap := s.gap
	if gap == 0 {
		gap = wakeGap
	}
	ctx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	var dialer net.Dialer // SO_BROADCAST is set by the Go runtime on UDP sockets
	conn, err := dialer.DialContext(ctx, "udp4", addr)
	if err != nil {
		return fmt.Errorf("wake: %w", err)
	}
	defer conn.Close()
	pkt := magicPacket(mac)
	for i := 0; i < wakePackets; i++ {
		if i > 0 {
			t := time.NewTimer(gap)
			select {
			case <-ctx.Done():
				t.Stop()
				return fmt.Errorf("wake: %w", ctx.Err())
			case <-t.C:
			}
		}
		dl, _ := ctx.Deadline()
		_ = conn.SetWriteDeadline(dl)
		if _, err := conn.Write(pkt); err != nil {
			return fmt.Errorf("wake: %w", err)
		}
	}
	return nil
}
