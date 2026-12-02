package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const procARPFixture = `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.1      0x1         0x2         AA:BB:CC:DD:EE:01     *        eth0
192.168.1.20     0x1         0x0         aa:bb:cc:dd:ee:20     *        eth0
192.168.1.21     0x1         0x2         00:00:00:00:00:00     *        eth0
192.168.1.22     0x1         0x6         aa:bb:cc:dd:ee:22     *        eth0
192.168.1.23     0x1         0x2         ff:ff:ff:ff:ff:ff     *        eth0
192.168.1.24     0x1         0x2         01:00:5e:00:00:fb     *        eth0
192.168.1.25     0x1         0x2         aa:bb:cc:dd:ee     *        eth0
192.168.1.26     0x1         zz          aa:bb:cc:dd:ee:26     *        eth0
fe80::1          0x1         0x2         aa:bb:cc:dd:ee:27     *        eth0
10.0.0.9         0x1         0x2         aa:bb:cc:dd:ee:09     *        wlan0
too short
`

func TestParseProcARP(t *testing.T) {
	got := parseProcARP([]byte(procARPFixture))
	want := []neighbour{
		{"aa:bb:cc:dd:ee:01", netip.MustParseAddr("192.168.1.1")},
		{"aa:bb:cc:dd:ee:22", netip.MustParseAddr("192.168.1.22")},
		{"aa:bb:cc:dd:ee:09", netip.MustParseAddr("10.0.0.9")},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

const arpAnFixture = `? (192.168.1.1) at 0:1c:b3:a:b:c on en0 ifscope [ethernet]
? (192.168.1.77) at (incomplete) on en0 ifscope [ethernet]
? (192.168.1.5) at AA:BB:CC:DD:EE:05 on en0 ifscope [ethernet]
fritz.box (192.168.1.2) at 10:22:33:44:55:66 on en0 ifscope [ethernet]
? (192.168.1.255) at ff:ff:ff:ff:ff:ff on en0 ifscope [ethernet]
? (224.0.0.251) at 1:0:5e:0:0:fb on en0 ifscope permanent [ethernet]
? (192.168.1.9) at 0:0:0:0:0:0 on en0 ifscope [ethernet]
? (fe80::1%en0) at 11:22:33:44:55:77 on en0 [ethernet]
? 192.168.1.3 at 11:22:33:44:55:88
random text
`

func TestParseArpAn(t *testing.T) {
	got := parseArpAn([]byte(arpAnFixture))
	want := []neighbour{
		{"00:1c:b3:0a:0b:0c", netip.MustParseAddr("192.168.1.1")},
		{"aa:bb:cc:dd:ee:05", netip.MustParseAddr("192.168.1.5")},
		{"10:22:33:44:55:66", netip.MustParseAddr("192.168.1.2")},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestProcARPFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "arp")
	if err := os.WriteFile(p, []byte(procARPFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	ns, err := procARP{p}.Neighbours(context.Background())
	if err != nil || len(ns) != 3 {
		t.Errorf("ns %v, err %v", ns, err)
	}
	if _, err := (procARP{filepath.Join(t.TempDir(), "missing")}).Neighbours(context.Background()); err == nil {
		t.Error("missing file accepted")
	}
}

func TestArpCmdRunError(t *testing.T) {
	a := arpCmd{run: func(context.Context) ([]byte, error) { return nil, errors.New("boom") }}
	if _, err := a.Neighbours(context.Background()); err == nil {
		t.Error("error swallowed")
	}
}

func pfx(s string) netip.Prefix { return netip.MustParsePrefix(s) }

func TestSweepSubnets(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	got := sweepSubnets([]ifaceInfo{
		{Name: "lo", Flags: up | net.FlagLoopback, Addrs: []netip.Prefix{pfx("127.0.0.1/8")}},
		{Name: "eth0", Flags: up, Addrs: []netip.Prefix{pfx("192.168.1.5/24"), pfx("fe80::1/64"), pfx("2001:db8::1/64")}},
		{Name: "docker0", Flags: up, Addrs: []netip.Prefix{pfx("172.17.0.1/16")}},
		{Name: "veth123", Flags: up, Addrs: []netip.Prefix{pfx("172.18.0.1/16")}},
		{Name: "br-1a2b", Flags: up, Addrs: []netip.Prefix{pfx("172.19.0.1/16")}},
		{Name: "utun3", Flags: up, Addrs: []netip.Prefix{pfx("10.8.0.2/24")}},
		{Name: "wlan0", Flags: 0, Addrs: []netip.Prefix{pfx("192.168.50.7/24")}}, // down
		{Name: "eth1", Flags: up, Addrs: []netip.Prefix{pfx("8.8.8.8/24")}},      // public
		{Name: "eth2", Flags: up, Addrs: []netip.Prefix{pfx("169.254.3.4/16")}},  // link-local
	})
	if len(got) != 1 || got[0] != pfx("192.168.1.0/24") {
		t.Errorf("got %v", got)
	}

	// A /16 is cut down to the /24 of the address, a /26 stays, /31 and /32 are skipped.
	got = sweepSubnets([]ifaceInfo{
		{Name: "en0", Flags: up, Addrs: []netip.Prefix{pfx("10.1.2.3/16"), pfx("172.16.5.70/26"), pfx("192.168.9.1/31"), pfx("192.168.10.1/32")}},
	})
	want := []netip.Prefix{pfx("10.1.2.0/24"), pfx("172.16.5.64/26")}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}

	// At most two, in a stable order, without duplicates.
	got = sweepSubnets([]ifaceInfo{
		{Name: "en0", Flags: up, Addrs: []netip.Prefix{pfx("192.168.3.1/24"), pfx("192.168.3.2/24"), pfx("192.168.2.1/24")}},
		{Name: "en1", Flags: up, Addrs: []netip.Prefix{pfx("10.0.0.1/24"), pfx("192.168.1.1/24")}},
	})
	if len(got) != 2 || got[0] != pfx("10.0.0.0/24") || got[1] != pfx("192.168.1.0/24") {
		t.Errorf("got %v", got)
	}
	if got := sweepSubnets(nil); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestSweepHosts(t *testing.T) {
	hosts := sweepHosts([]netip.Prefix{pfx("192.168.1.0/24")}, []netip.Prefix{pfx("192.168.1.5/24")})
	if len(hosts) != 253 {
		t.Fatalf("%d hosts", len(hosts))
	}
	for _, a := range hosts {
		if a == netip.MustParseAddr("192.168.1.0") || a == netip.MustParseAddr("192.168.1.255") || a == netip.MustParseAddr("192.168.1.5") {
			t.Errorf("host %v must not be swept", a)
		}
	}
	if hosts[0] != netip.MustParseAddr("192.168.1.1") || hosts[len(hosts)-1] != netip.MustParseAddr("192.168.1.254") {
		t.Errorf("range %v..%v", hosts[0], hosts[len(hosts)-1])
	}
	if got := sweepHosts([]netip.Prefix{pfx("172.16.5.64/26")}, nil); len(got) != 62 {
		t.Errorf("/26: %d hosts", len(got))
	}
	// A public range is never swept, even if someone passes it.
	if got := sweepHosts([]netip.Prefix{pfx("8.8.8.0/24")}, nil); len(got) != 0 {
		t.Errorf("public: %d hosts", len(got))
	}
}

func TestSweepBoundedAndPrivateOnly(t *testing.T) {
	hosts := sweepHosts([]netip.Prefix{pfx("192.168.1.0/24"), pfx("10.0.0.0/24")}, nil)
	hosts = append(hosts, netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("2001:db8::1")) // defensive filter
	var cur, peak, n atomic.Int32
	var mu sync.Mutex
	var targets []string
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		c := cur.Add(1)
		defer cur.Add(-1)
		for {
			p := peak.Load()
			if c <= p || peak.CompareAndSwap(p, c) {
				break
			}
		}
		n.Add(1)
		mu.Lock()
		targets = append(targets, network+" "+addr)
		mu.Unlock()
		time.Sleep(time.Millisecond)
		return nil, errors.New("refused")
	}
	attempts := sweep(context.Background(), hosts, dial)
	if int(n.Load()) != attempts || attempts != 2*254 {
		t.Errorf("attempts %d (counted %d), want %d", attempts, n.Load(), 2*254)
	}
	if peak.Load() > sweepConcurrency {
		t.Errorf("peak concurrency %d > %d", peak.Load(), sweepConcurrency)
	}
	for _, tg := range targets {
		if !strings.HasPrefix(tg, "tcp 192.168.") && !strings.HasPrefix(tg, "tcp 10.0.0.") || !strings.HasSuffix(tg, ":9") {
			t.Errorf("unexpected target %q", tg)
		}
	}
}

func TestSweepDeadline(t *testing.T) {
	hosts := sweepHosts([]netip.Prefix{pfx("192.168.1.0/24")}, nil)
	var n atomic.Int32
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		n.Add(1)
		<-ctx.Done() // a silent host: only the dial timeout ends it
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	attempts := sweep(ctx, hosts, dial)
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("sweep took %v after the deadline", el)
	}
	if attempts >= len(hosts) || attempts == 0 {
		t.Errorf("attempts %d of %d", attempts, len(hosts))
	}
}

func TestSweepClosesConnections(t *testing.T) {
	var closed atomic.Int32
	dial := func(context.Context, string, string) (net.Conn, error) { return &countConn{closed: &closed}, nil }
	sweep(context.Background(), []netip.Addr{netip.MustParseAddr("192.168.1.2"), netip.MustParseAddr("192.168.1.3")}, dial)
	if closed.Load() != 2 {
		t.Errorf("%d connections closed", closed.Load())
	}
}

type countConn struct {
	net.Conn
	closed *atomic.Int32
}

func (c *countConn) Close() error { c.closed.Add(1); return nil }

// --- discover and lookup ---------------------------------------------------------

type fakeSource struct {
	ns  []neighbour
	err error
	mu  sync.Mutex
	n   int
}

func (f *fakeSource) Neighbours(context.Context) ([]neighbour, error) {
	f.mu.Lock()
	f.n++
	f.mu.Unlock()
	return append([]neighbour(nil), f.ns...), f.err
}

func nb(mac, ip string) neighbour { return neighbour{mac, netip.MustParseAddr(ip)} }

func discoverHandler(t *testing.T, src *fakeSource, lines ...string) *testHandler {
	t.Helper()
	th := start(t, devicesCfg(t, 30, lines...), "de")
	th.handler.nb = src
	th.handler.reverse = func(_ context.Context, addr string) ([]string, error) {
		switch addr {
		case "192.168.1.1":
			return []string{"fritz.box."}, nil
		case "192.168.1.30":
			return []string{"Zeta.lan."}, nil
		case "192.168.1.31":
			return []string{"alpha.lan."}, nil
		case "192.168.1.40":
			return []string{"bad name!."}, nil
		}
		return nil, errors.New("no such host")
	}
	return th
}

func discoverList(t *testing.T, th *testHandler, payload any) ([]foundDevice, error) {
	t.Helper()
	raw, err := act(t, th, "discover", payload)
	if err != nil {
		return nil, err
	}
	var out []foundDevice
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func TestDiscoverMergeSortAndKnown(t *testing.T) {
	src := &fakeSource{ns: []neighbour{
		nb("aa:bb:cc:00:00:09", "192.168.1.9"), // no name
		nb("aa:bb:cc:00:00:30", "192.168.1.30"),
		nb("aa:bb:cc:00:00:02", "192.168.1.2"), // no name, lower IP
		nb("aa:bb:cc:00:00:31", "192.168.1.31"),
		nb("aa:bb:cc:00:00:01", "192.168.1.1"),
		nb("aa:bb:cc:00:00:40", "192.168.1.40"),  // unusable name
		nb("aa:bb:cc:00:00:01", "192.168.1.100"), // same MAC again: one entry
		nb("aa:bb:cc:00:00:10", "192.168.1.10"),  // no name, IP 10 sorts after 9 numerically
	}}
	th := discoverHandler(t, src, "Alpha-PC;AA-BB-CC-00-00-31")
	got, err := discoverList(t, th, nil)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, d := range got {
		order = append(order, d.IP)
	}
	want := "192.168.1.31,192.168.1.1,192.168.1.30,192.168.1.2,192.168.1.9,192.168.1.10,192.168.1.40"
	if strings.Join(order, ",") != want {
		t.Errorf("order = %v\nwant     %s", order, want)
	}
	byIP := map[string]foundDevice{}
	for _, d := range got {
		byIP[d.IP] = d
	}
	if d := byIP["192.168.1.1"]; d.Hostname != "fritz.box" || d.MAC != "aa:bb:cc:00:00:01" || d.Known || d.Vendor != "" {
		t.Errorf("fritz = %+v", d)
	}
	if d := byIP["192.168.1.31"]; !d.Known || d.Hostname != "alpha.lan" {
		t.Errorf("known = %+v", d)
	}
	if d := byIP["192.168.1.30"]; d.Known {
		t.Errorf("unknown marked known: %+v", d)
	}
	if d := byIP["192.168.1.40"]; d.Hostname != "" {
		t.Errorf("unusable name kept: %+v", d)
	}
	// Without scan nothing is dialled.
	if src.n != 1 {
		t.Errorf("table read %d times", src.n)
	}
}

func TestDiscoverEmptyIsArray(t *testing.T) {
	th := discoverHandler(t, &fakeSource{})
	raw, err := act(t, th, "discover", nil)
	if err != nil || string(raw) != "[]" {
		t.Errorf("%s, %v", raw, err)
	}
}

func TestDiscoverErrors(t *testing.T) {
	th := discoverHandler(t, &fakeSource{err: errors.New("no table")})
	if _, err := act(t, th, "discover", nil); code(err) != "discovery_failed" {
		t.Errorf("err = %v", err)
	}
	for _, p := range []any{`[]`, `{"scan":"yes"}`, `{"scan":true,"all":true}`, `{`} {
		if _, err := act(t, th, "discover", p); code(err) != "invalid_args" {
			t.Errorf("payload %v: %v", p, err)
		}
	}
	// One search at a time.
	th.handler.scanMu.Lock()
	if _, err := act(t, th, "discover", nil); code(err) != "busy" {
		t.Errorf("busy: %v", err)
	}
	th.handler.scanMu.Unlock()
	// Unsupported platforms say so.
	if _, err := (unsupportedSource{}).Neighbours(context.Background()); err == nil {
		t.Error("unsupported source succeeded")
	}
}

func TestDiscoverScanSweepsPrivateSubnetsOnly(t *testing.T) {
	src := &fakeSource{ns: []neighbour{nb("aa:bb:cc:00:00:01", "192.168.1.1")}}
	th := discoverHandler(t, src)
	up := net.FlagUp
	th.handler.ifaces = func() ([]ifaceInfo, error) {
		return []ifaceInfo{
			{Name: "eth0", Flags: up, Addrs: []netip.Prefix{pfx("192.168.1.5/24")}},
			{Name: "docker0", Flags: up, Addrs: []netip.Prefix{pfx("172.17.0.1/16")}},
			{Name: "eth1", Flags: up, Addrs: []netip.Prefix{pfx("93.184.216.34/24")}},
		}, nil
	}
	var n atomic.Int32
	var bad atomic.Int32
	th.handler.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		n.Add(1)
		if !strings.HasPrefix(addr, "192.168.1.") || addr == "192.168.1.5:9" {
			bad.Add(1)
		}
		return nil, errors.New("refused")
	}
	got, err := discoverList(t, th, map[string]any{"scan": true})
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if n.Load() != 253 || bad.Load() != 0 {
		t.Errorf("%d dials, %d to wrong targets", n.Load(), bad.Load())
	}
	// scan:false dials nothing.
	n.Store(0)
	if _, err := discoverList(t, th, map[string]any{"scan": false}); err != nil || n.Load() != 0 {
		t.Errorf("scan:false dialled %d times (%v)", n.Load(), err)
	}
}

func TestDiscoverScanRespectsBudget(t *testing.T) {
	th := discoverHandler(t, &fakeSource{})
	th.handler.sweepBudget = 100 * time.Millisecond
	th.handler.ifaces = func() ([]ifaceInfo, error) {
		return []ifaceInfo{{Name: "eth0", Flags: net.FlagUp, Addrs: []netip.Prefix{pfx("192.168.1.5/24")}}}, nil
	}
	th.handler.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	start := time.Now()
	if _, err := discoverList(t, th, map[string]any{"scan": true}); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Errorf("scan took %v", el)
	}
	th.handler.ifaces = func() ([]ifaceInfo, error) { return nil, errors.New("no interfaces") }
	if _, err := discoverList(t, th, map[string]any{"scan": true}); code(err) != "discovery_failed" {
		t.Errorf("err = %v", err)
	}
}

func TestLookup(t *testing.T) {
	src := &fakeSource{ns: []neighbour{nb("aa:bb:cc:00:00:30", "192.168.1.30"), nb("aa:bb:cc:00:00:99", "192.168.1.99")}}
	th := discoverHandler(t, src)
	call := func(p any) map[string]any {
		raw, err := act(t, th, "lookup", p)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return m
	}
	if m := call(map[string]any{"mac": "AA-BB-CC-00-00-30"}); m["found"] != true || m["ip"] != "192.168.1.30" || m["hostname"] != "Zeta.lan" {
		t.Errorf("found = %v", m)
	}
	if m := call(map[string]any{"mac": "aa:bb:cc:00:00:99"}); m["found"] != true || m["ip"] != "192.168.1.99" || m["hostname"] != "" {
		t.Errorf("no name = %v", m)
	}
	if m := call(map[string]any{"mac": "aa:bb:cc:00:00:55"}); m["found"] != false || m["ip"] != "" {
		t.Errorf("unknown = %v", m)
	}
	if _, err := act(t, th, "lookup", map[string]any{"mac": "nope"}); code(err) != "invalid_args" {
		t.Errorf("invalid: %v", err)
	}
	if _, err := act(t, th, "lookup", nil); code(err) != "invalid_args" {
		t.Errorf("no payload: %v", err)
	}
	// An unreadable table is "not found", not an error.
	src.err = errors.New("no table")
	if m := call(map[string]any{"mac": "aa:bb:cc:00:00:30"}); m["found"] != false {
		t.Errorf("unreadable table = %v", m)
	}
	var _ pluginsdk.Handler = th.handler
}

func TestDefaultSourceMatchesPlatform(t *testing.T) {
	if defaultSource() == nil {
		t.Fatal("no source")
	}
}
