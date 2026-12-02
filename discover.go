package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Discovery reads the operating system's neighbour (ARP) table. It never
// sends anything itself except the optional sweep, which only touches the
// private IPv4 /24 networks of the host's own interfaces.

const (
	sweepPort        = 9 // discard; a refusal is as good as an answer: the OS has done ARP
	sweepDialTimeout = 300 * time.Millisecond
	sweepConcurrency = 32
	sweepBudget      = 6 * time.Second // the core waits 10 s for an action
	maxSweepSubnets  = 2
	arpCmdTimeout    = 5 * time.Second
	dnsTimeout       = time.Second
	dnsBudget        = 2 * time.Second
	dnsConcurrency   = 16
)

// neighbour is one entry of the neighbour table.
type neighbour struct {
	MAC string // normalised
	IP  netip.Addr
}

// neighbourSource reads the neighbour table (Linux: /proc/net/arp, macOS:
// arp -an); tests use fixtures.
type neighbourSource interface {
	Neighbours(ctx context.Context) ([]neighbour, error)
}

var errUnsupportedPlatform = errors.New("reading the neighbour table is not supported on this platform")

func defaultSource() neighbourSource {
	switch runtime.GOOS {
	case "linux":
		return procARP{path: "/proc/net/arp"}
	case "darwin":
		return arpCmd{run: func(ctx context.Context) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, arpCmdTimeout)
			defer cancel()
			return exec.CommandContext(ctx, "/usr/sbin/arp", "-an").Output() // fixed argv, no shell
		}}
	}
	return unsupportedSource{}
}

type unsupportedSource struct{}

func (unsupportedSource) Neighbours(context.Context) ([]neighbour, error) {
	return nil, errUnsupportedPlatform
}

// procARP reads /proc/net/arp.
type procARP struct{ path string }

func (p procARP) Neighbours(context.Context) ([]neighbour, error) {
	raw, err := os.ReadFile(p.path)
	if err != nil {
		return nil, err
	}
	return parseProcARP(raw), nil
}

// parseProcARP parses /proc/net/arp: complete entries (flags 0x2) with a
// usable unicast MAC; incomplete, zero, broadcast and multicast are skipped.
func parseProcARP(raw []byte) []neighbour {
	var out []neighbour
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for first := true; sc.Scan(); {
		if first { // header
			first = false
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 4 {
			continue
		}
		flags, err := strconv.ParseUint(strings.TrimPrefix(f[2], "0x"), 16, 32)
		if err != nil || flags&0x2 == 0 {
			continue
		}
		if n, ok := makeNeighbour(f[3], f[0]); ok {
			out = append(out, n)
		}
	}
	return out
}

// arpCmd runs `arp -an` (macOS).
type arpCmd struct {
	run func(ctx context.Context) ([]byte, error)
}

func (a arpCmd) Neighbours(ctx context.Context) ([]neighbour, error) {
	raw, err := a.run(ctx)
	if err != nil {
		return nil, fmt.Errorf("arp: %w", err)
	}
	return parseArpAn(raw), nil
}

// parseArpAn parses `arp -an` output:
//
//	? (192.168.1.1) at 0:1c:b3:a:b:c on en0 ifscope [ethernet]
//	? (192.168.1.77) at (incomplete) on en0 ifscope [ethernet]
//
// macOS prints octets without leading zeros.
func parseArpAn(raw []byte) []neighbour {
	var out []neighbour
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := sc.Text()
		open, closeP := strings.Index(line, "("), strings.Index(line, ")")
		if open < 0 || closeP < open {
			continue
		}
		ip := line[open+1 : closeP]
		rest := strings.Fields(line[closeP+1:])
		if len(rest) < 2 || rest[0] != "at" {
			continue
		}
		if n, ok := makeNeighbour(rest[1], ip); ok {
			out = append(out, n)
		}
	}
	return out
}

// makeNeighbour validates one table row.
func makeNeighbour(mac, ip string) (neighbour, bool) {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() {
		return neighbour{}, false
	}
	norm, ok := tableMAC(mac)
	if !ok {
		return neighbour{}, false
	}
	return neighbour{MAC: norm, IP: addr}, true
}

// tableMAC normalises a MAC of a neighbour table: colon separated with
// one or two hex digits per octet. All-zero, broadcast and multicast
// addresses are not devices.
func tableMAC(s string) (string, bool) {
	parts := strings.Split(strings.ToLower(s), ":")
	if len(parts) != 6 {
		return "", false
	}
	padded := make([]string, 6)
	for i, p := range parts {
		if len(p) == 1 {
			p = "0" + p
		}
		if len(p) != 2 {
			return "", false
		}
		padded[i] = p
	}
	mac, norm, err := parseMAC(strings.Join(padded, ":"))
	if err != nil || mac[0]&1 == 1 {
		return "", false
	}
	return norm, true
}

// --- sweep ---------------------------------------------------------------------

// ifaceInfo is what subnet selection needs of a network interface.
type ifaceInfo struct {
	Name  string
	Flags net.Flags
	Addrs []netip.Prefix
}

func systemInterfaces() ([]ifaceInfo, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []ifaceInfo
	for _, ifc := range ifs {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		info := ifaceInfo{Name: ifc.Name, Flags: ifc.Flags}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				if p, ok := netip.AddrFromSlice(ipn.IP); ok {
					ones, _ := ipn.Mask.Size()
					info.Addrs = append(info.Addrs, netip.PrefixFrom(p.Unmap(), ones))
				}
			}
		}
		out = append(out, info)
	}
	return out, nil
}

// virtualPrefixes are interface names that are not the home LAN: loopback,
// container and VM bridges, tunnels, Apple's peer-to-peer interfaces.
var virtualPrefixes = []string{"lo", "docker", "veth", "br-", "virbr", "cni", "flannel", "cali", "tun", "tap", "utun",
	"awdl", "llw", "bridge", "vmnet", "vboxnet", "tailscale", "wg", "zt", "anpi", "ap"}

func virtualInterface(name string) bool {
	n := strings.ToLower(name)
	return slices.ContainsFunc(virtualPrefixes, func(p string) bool { return strings.HasPrefix(n, p) })
}

// sweepSubnets picks the networks to sweep: the /24 (or the smaller actual
// network) around each private IPv4 address of an up, non-loopback,
// non-virtual interface; no duplicates, at most maxSweepSubnets, in a
// stable order. A prefix shorter than /24 is cut down to the /24 of the
// address.
func sweepSubnets(ifs []ifaceInfo) []netip.Prefix {
	var out []netip.Prefix
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || virtualInterface(ifc.Name) {
			continue
		}
		for _, p := range ifc.Addrs {
			a := p.Addr()
			if !a.Is4() || !a.IsPrivate() || p.Bits() > 30 {
				continue
			}
			bits := p.Bits()
			if bits < 24 {
				bits = 24
			}
			sub := netip.PrefixFrom(a, bits).Masked()
			if !slices.Contains(out, sub) {
				out = append(out, sub)
			}
		}
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	if len(out) > maxSweepSubnets {
		out = out[:maxSweepSubnets]
	}
	return out
}

// sweepHosts lists the host addresses of the subnets (no network and
// broadcast address, not the host's own addresses), at most 254 per subnet.
func sweepHosts(subnets []netip.Prefix, own []netip.Prefix) []netip.Addr {
	var out []netip.Addr
	for _, s := range subnets {
		n := 0
		for a := s.Addr().Next(); s.Contains(a) && n < 254; a = a.Next() {
			last := a.Next()
			if !s.Contains(last) { // the broadcast address
				break
			}
			if !a.IsPrivate() || slices.ContainsFunc(own, func(p netip.Prefix) bool { return p.Addr() == a }) {
				continue
			}
			out = append(out, a)
			n++
		}
	}
	return out
}

// dialFunc is net.Dialer.DialContext.
type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// sweep makes the OS resolve every host with a TCP connect to port 9 (the
// result is irrelevant: a refusal also needs ARP). Concurrency is bounded
// and the whole sweep ends at the deadline of ctx. It returns the number
// of attempts started.
func sweep(ctx context.Context, hosts []netip.Addr, dial dialFunc) int {
	var wg sync.WaitGroup
	work := make(chan netip.Addr)
	var mu sync.Mutex
	attempts := 0
	for i := 0; i < sweepConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for a := range work {
				// Defensive: never anything but private IPv4.
				if !a.Is4() || !a.IsPrivate() {
					continue
				}
				mu.Lock()
				attempts++
				mu.Unlock()
				c, cancel := context.WithTimeout(ctx, sweepDialTimeout)
				if conn, err := dial(c, "tcp", net.JoinHostPort(a.String(), strconv.Itoa(sweepPort))); err == nil {
					_ = conn.Close()
				}
				cancel()
			}
		}()
	}
loop:
	for _, a := range hosts {
		select {
		case work <- a:
		case <-ctx.Done():
			break loop
		}
	}
	close(work)
	wg.Wait()
	return attempts
}

// --- discover / lookup ---------------------------------------------------------

// foundDevice is one entry of the discover answer.
type foundDevice struct {
	MAC      string `json:"mac"`
	IP       string `json:"ip"`
	Hostname string `json:"hostname,omitempty"`
	Vendor   string `json:"vendor,omitempty"` // not filled: no OUI database
	Known    bool   `json:"known"`            // a computer with this MAC is already set up
}

// lookupFunc is net.Resolver.LookupAddr.
type lookupFunc func(ctx context.Context, addr string) ([]string, error)

func (h *handler) source() neighbourSource {
	if h.nb != nil {
		return h.nb
	}
	return defaultSource()
}

func (h *handler) interfaces() ([]ifaceInfo, error) {
	if h.ifaces != nil {
		return h.ifaces()
	}
	return systemInterfaces()
}

func (h *handler) dialer() dialFunc {
	if h.dial != nil {
		return h.dial
	}
	return (&net.Dialer{}).DialContext
}

func (h *handler) resolver() lookupFunc {
	if h.reverse != nil {
		return h.reverse
	}
	return net.DefaultResolver.LookupAddr
}

// reverseName is the reverse DNS name of ip ("" if none or unusable), the
// trailing dot trimmed.
func reverseName(ctx context.Context, look lookupFunc, ip netip.Addr) string {
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	names, err := look(ctx, ip.String())
	if err != nil || len(names) == 0 {
		return ""
	}
	n := strings.TrimSuffix(names[0], ".")
	if !validHost(n) {
		return ""
	}
	return n
}

// dedupe keeps one entry per MAC (the lowest IP), sorted by IP.
func dedupe(ns []neighbour) []neighbour {
	slices.SortFunc(ns, func(a, b neighbour) int { return a.IP.Compare(b.IP) })
	seen := map[string]bool{}
	out := ns[:0:0]
	for _, n := range ns {
		if !seen[n.MAC] {
			seen[n.MAC] = true
			out = append(out, n)
		}
	}
	return out
}

// actionDiscover lists the neighbours, sorted by host name (named first,
// case-insensitive), then IP. With {"scan": true} the table is populated by
// a bounded sweep of the host's own private /24 networks first.
func (h *handler) actionDiscover(ctx context.Context, payload []byte) (any, error) {
	var in struct {
		Scan bool `json:"scan"`
	}
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := jsonUnmarshalStrict(payload, &in); err != nil {
			return nil, errArgs("payload must be an object like {\"scan\": true}")
		}
	}
	if !h.scanMu.TryLock() {
		return nil, errCode("busy", "a search is already running")
	}
	defer h.scanMu.Unlock()
	if in.Scan {
		if err := h.sweepOnce(ctx); err != nil {
			return nil, err
		}
	}
	ns, err := h.source().Neighbours(ctx)
	if err != nil {
		return nil, errCode("discovery_failed", "reading the neighbour table failed: "+err.Error())
	}
	ns = dedupe(ns)
	names := h.reverseAll(ctx, ns)
	h.mu.Lock()
	known := map[string]bool{}
	for _, e := range h.entries {
		known[e.spec.MAC] = true
	}
	h.mu.Unlock()
	out := make([]foundDevice, 0, len(ns))
	for i, n := range ns {
		out = append(out, foundDevice{MAC: n.MAC, IP: n.IP.String(), Hostname: names[i], Known: known[n.MAC]})
	}
	slices.SortStableFunc(out, func(a, b foundDevice) int {
		if (a.Hostname == "") != (b.Hostname == "") {
			if a.Hostname == "" {
				return 1
			}
			return -1
		}
		if c := strings.Compare(strings.ToLower(a.Hostname), strings.ToLower(b.Hostname)); c != 0 {
			return c
		}
		return netip.MustParseAddr(a.IP).Compare(netip.MustParseAddr(b.IP))
	})
	return out, nil
}

// sweepOnce populates the neighbour table with a bounded sweep of the host's
// own private /24 networks (see sweepSubnets), within the sweep budget.
func (h *handler) sweepOnce(ctx context.Context) error {
	ifs, err := h.interfaces()
	if err != nil {
		return errCode("discovery_failed", "listing the network interfaces failed")
	}
	var own []netip.Prefix
	for _, i := range ifs {
		own = append(own, i.Addrs...)
	}
	hosts := sweepHosts(sweepSubnets(ifs), own)
	budget := h.sweepBudget
	if budget == 0 {
		budget = sweepBudget
	}
	sctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	sweep(sctx, hosts, h.dialer())
	return nil
}

// tableLookup finds the IP of a MAC in the neighbour table (no scan).
func (h *handler) tableLookup(ctx context.Context, mac string) (netip.Addr, bool) {
	ns, err := h.source().Neighbours(ctx)
	if err != nil {
		return netip.Addr{}, false
	}
	for _, n := range dedupe(ns) {
		if n.MAC == mac {
			return n.IP, true
		}
	}
	return netip.Addr{}, false
}

// reverseAll resolves all names, bounded in concurrency and in total time.
func (h *handler) reverseAll(ctx context.Context, ns []neighbour) []string {
	names := make([]string, len(ns))
	ctx, cancel := context.WithTimeout(ctx, dnsBudget)
	defer cancel()
	look := h.resolver()
	sem := make(chan struct{}, dnsConcurrency)
	var wg sync.WaitGroup
	for i, n := range ns {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			names[i] = reverseName(ctx, look, n.IP)
		}()
	}
	wg.Wait()
	return names
}

// actionLookup finds a MAC in the neighbour table (no scan):
// {found, ip, hostname}. A table that cannot be read is "not found".
func (h *handler) actionLookup(ctx context.Context, payload []byte) (any, error) {
	mac, err := parseMACPayload(payload)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"found": false, "ip": "", "hostname": ""}
	if ip, ok := h.tableLookup(ctx, mac); ok {
		res["found"], res["ip"] = true, ip.String()
		res["hostname"] = reverseName(ctx, h.resolver(), ip)
	}
	return res, nil
}
