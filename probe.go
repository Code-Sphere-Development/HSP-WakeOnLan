package main

import (
	"context"
	"net"
	"strconv"
	"sync"
	"time"
)

const (
	probeTimeout     = 2 * time.Second
	probeConcurrency = 8
)

// defaultCheckPorts are tried when a device has no check_port.
var defaultCheckPorts = []int{22, 445, 3389, 80}

// prober decides whether a host is online by opening TCP connections (no
// ICMP: that needs root). Only a completed connection counts; a refusal
// does not, so a closed port is never mistaken for an answer.
type prober struct {
	dial    func(ctx context.Context, network, addr string) (net.Conn, error) // nil: net.Dialer
	timeout time.Duration                                                     // 0: probeTimeout
	ports   []int                                                             // nil: defaultCheckPorts
	once    sync.Once
	sem     chan struct{} // bounds the simultaneous connection attempts
}

func (p *prober) init() { p.once.Do(func() { p.sem = make(chan struct{}, probeConcurrency) }) }

// online probes d.Host: the check port if set, else the default ports in
// parallel (at most probeConcurrency attempts at once). The first completed
// connection wins and cancels the rest.
func (p *prober) online(ctx context.Context, d deviceSpec) bool {
	p.init()
	ports := p.ports
	if ports == nil {
		ports = defaultCheckPorts
	}
	if d.CheckPort != 0 {
		ports = []int{d.CheckPort}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	// Cancel the losers, then wait for them: no attempt outlives the call.
	defer wg.Wait()
	defer cancel()
	res := make(chan bool, len(ports))
	for _, port := range ports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res <- p.try(ctx, net.JoinHostPort(d.Host, strconv.Itoa(port)))
		}()
	}
	for range ports {
		if <-res {
			return true
		}
	}
	return false
}

func (p *prober) try(ctx context.Context, addr string) bool {
	sem := p.sem
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return false
	}
	to := p.timeout
	if to == 0 {
		to = probeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	dial := p.dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	conn, err := dial(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
