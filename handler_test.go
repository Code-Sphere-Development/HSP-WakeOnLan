package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

type stateRec struct {
	avail pluginsdk.Availability
	rep   map[string]any
}

type fakeSink struct {
	mu      sync.Mutex
	devices map[string]pluginsdk.Device // current devices by ID
	upserts []string                    // IDs in order of reporting
	removes []string
	states  map[string]stateRec
	logs    []string
}

func newSink() *fakeSink {
	return &fakeSink{devices: map[string]pluginsdk.Device{}, states: map[string]stateRec{}}
}

func (s *fakeSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[d.ExternalID] = d
	s.upserts = append(s.upserts, d.ExternalID)
	return nil
}

func (s *fakeSink) RemoveDevice(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.devices, id)
	s.removes = append(s.removes, id)
	return nil
}

func (s *fakeSink) State(id string, a pluginsdk.Availability, rep any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := stateRec{avail: a}
	if rep != nil {
		b, _ := json.Marshal(rep)
		_ = json.Unmarshal(b, &r.rep)
	}
	s.states[id] = r
	return nil
}

func (s *fakeSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+": "+sprintf(format, args...))
}

func (s *fakeSink) state(id string) (stateRec, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.states[id]
	return r, ok
}

func (s *fakeSink) logged(level string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range s.logs {
		if strings.HasPrefix(l, level+":") {
			out = append(out, l)
		}
	}
	return out
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// testHandler is a started handler with fake sink and clock, no loop, a
// counting loopback dialer and a loopback UDP target.
type testHandler struct {
	*handler
	out    *fakeSink
	clock  *fakeClock
	dials  atomic.Int32
	packet chan []byte
}

func start(t *testing.T, raw json.RawMessage, locale string) *testHandler {
	t.Helper()
	return startIn(t, raw, locale, t.TempDir())
}

// startIn is start with the plugin's data directory dir.
func startIn(t *testing.T, raw json.RawMessage, locale, dir string) *testHandler {
	t.Helper()
	th := &testHandler{handler: &handler{}, out: newSink(), clock: &fakeClock{t: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}}
	addr, got := udpListener(t)
	th.packet = got
	th.handler.locale = locale
	th.handler.dataDir = dir
	th.handler.manual = true
	th.handler.now = th.clock.Now
	th.handler.snd = sender{target: addr, gap: time.Millisecond}
	th.handler.pr.ports = []int{closedPort(t)}
	// Never touch the real network or the real neighbour table in tests.
	th.handler.nb = &fakeSource{}
	th.handler.ifaces = func() ([]ifaceInfo, error) { return nil, nil }
	th.handler.dial = func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no network in tests") }
	th.handler.reverse = func(context.Context, string) ([]string, error) { return nil, errors.New("no DNS in tests") }
	th.handler.pr.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		th.dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := th.handler.start(ctx, th.out, raw); err != nil {
		t.Fatal(err)
	}
	return th
}

func devicesCfg(t *testing.T, poll int, lines ...string) json.RawMessage {
	t.Helper()
	return cfgJSON(t, lines, poll)
}

func capKeys(d pluginsdk.Device) map[string]pluginsdk.Capability {
	m := map[string]pluginsdk.Capability{}
	for _, c := range d.Capabilities {
		m[c.Key] = c
	}
	return m
}

func TestStartReportsDevices(t *testing.T) {
	port := tcpListener(t)
	th := start(t, devicesCfg(t, 30,
		"Büro-PC;AA:BB:CC:DD:EE:FF;127.0.0.1;;;"+itoa(port),
		"Kein Host;11:22:33:44:55:66"), "de")
	if len(th.out.devices) != 2 {
		t.Fatalf("devices = %v", th.out.upserts)
	}
	d := th.out.devices["wol-aabbccddeeff"]
	if d.Name != "Büro-PC" || len(d.Identifiers) != 1 || d.Identifiers[0] != (pluginsdk.Identifier{Kind: "mac", Value: "aa:bb:cc:dd:ee:ff"}) {
		t.Errorf("device = %+v", d)
	}
	caps := capKeys(d)
	if len(caps) != 3 {
		t.Fatalf("capabilities = %+v", d.Capabilities)
	}
	if c := caps["wake"]; c.Type != pluginsdk.TypeButton || c.Name != "Einschalten" || c.ExternalID != "wol-aabbccddeeff/wake" || c.Diagnostic {
		t.Errorf("wake = %+v", c)
	}
	if c := caps["online"]; c.Type != pluginsdk.TypeBinarySensor || c.DisplayHint != "connectivity" || c.Name != "Online" {
		t.Errorf("online = %+v", c)
	}
	if c := caps["mac"]; c.Type != pluginsdk.TypeSensor || !c.Diagnostic || c.Name != "MAC-Adresse" {
		t.Errorf("mac = %+v", c)
	}
	if r, _ := th.out.state("wol-aabbccddeeff/mac"); r.avail != pluginsdk.Available || r.rep["value"] != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("mac state = %+v", r)
	}
	if r, ok := th.out.state("wol-aabbccddeeff/online"); !ok || r.avail != pluginsdk.Unknown {
		t.Errorf("online before the first probe = %+v, %v", r, ok)
	}
	// A device without a host has no online sensor.
	caps = capKeys(th.out.devices["wol-112233445566"])
	if _, ok := caps["online"]; ok || len(caps) != 2 {
		t.Errorf("hostless capabilities = %+v", caps)
	}
	if _, ok := th.out.state("wol-112233445566/online"); ok {
		t.Error("state of a missing online sensor reported")
	}
}

func TestStartEnglishNames(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "PC;aa:bb:cc:dd:ee:ff;h"), "en")
	caps := capKeys(th.out.devices["wol-aabbccddeeff"])
	if caps["wake"].Name != "Wake" || caps["mac"].Name != "MAC address" || caps["online"].Name != "Online" {
		t.Errorf("capabilities = %+v", caps)
	}
}

func TestStartInvalidConfigReportsNothing(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "PC;nonsense"), "de")
	if len(th.out.upserts) != 0 || len(th.out.logged("warn")) != 1 {
		t.Errorf("upserts %v, logs %v", th.out.upserts, th.out.logs)
	}
	if err := th.Command(context.Background(), "wol-aabbccddeeff/wake", "press", nil); err == nil {
		t.Error("command on an unknown device succeeded")
	}
}

func TestProbeStateAndLogging(t *testing.T) {
	// The probe target is a TCP listener we can close to take the host down.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	th := start(t, devicesCfg(t, 30, "PC;aa:bb:cc:dd:ee:ff;127.0.0.1;;;"+itoa(port)), "de")
	ctx := context.Background()
	id := "wol-aabbccddeeff/online"

	th.tick(ctx)
	if r, _ := th.out.state(id); r.avail != pluginsdk.Available || r.rep["on"] != true {
		t.Fatalf("after the first probe: %+v", r)
	}
	// Not due yet: no probe.
	n := th.dials.Load()
	th.clock.Add(29 * time.Second)
	th.tick(ctx)
	if th.dials.Load() != n {
		t.Error("probed before the poll interval")
	}
	// The host goes down: reported offline, one info log.
	l.Close()
	th.clock.Add(time.Second)
	th.tick(ctx)
	if r, _ := th.out.state(id); r.avail != pluginsdk.Available || r.rep["on"] != false {
		t.Fatalf("after shutdown: %+v", r)
	}
	// Staying offline logs nothing more.
	for i := 0; i < 3; i++ {
		th.clock.Add(30 * time.Second)
		th.tick(ctx)
	}
	logs := th.out.logged("info")
	if len(logs) != 1 || !strings.Contains(logs[0], "PC (aa:bb:cc:dd:ee:ff) is offline") {
		t.Errorf("logs = %q", th.out.logs)
	}
	if len(th.out.logged("warn")) != 0 {
		t.Errorf("warnings: %q", th.out.logs)
	}
}

func TestFastPollWindowAfterWake(t *testing.T) {
	port := closedPort(t) // offline host
	th := start(t, devicesCfg(t, 60, "PC;aa:bb:cc:dd:ee:ff;127.0.0.1;;;"+itoa(port)), "de")
	ctx := context.Background()
	th.tick(ctx) // first probe: offline
	if r, _ := th.out.state("wol-aabbccddeeff/online"); r.rep["on"] != false {
		t.Fatalf("state = %+v", r)
	}
	probes := func(advance time.Duration) int32 {
		before := th.dials.Load()
		th.clock.Add(advance)
		th.tick(ctx)
		return th.dials.Load() - before
	}
	// Without a wake, 5 s later nothing is due (interval 60 s).
	if n := probes(5 * time.Second); n != 0 {
		t.Fatalf("%d probes 5 s after the first without a wake", n)
	}

	if err := th.Command(ctx, "wol-aabbccddeeff/wake", "press", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		select {
		case p := <-th.packet:
			if len(p) != 102 {
				t.Errorf("packet of %d bytes", len(p))
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("packet %d missing", i)
		}
	}
	// Every 5 s for the next two minutes, not earlier.
	if n := probes(4 * time.Second); n != 0 {
		t.Errorf("%d probes 4 s after the wake", n)
	}
	for i := 0; i < 23; i++ {
		if n := probes(5 * time.Second); n != 1 {
			t.Fatalf("step %d: %d probes, want 1", i, n)
		}
	}
	// The window is over (more than 2 minutes after the wake): back to 60 s.
	th.clock.Add(5 * time.Second)
	th.tick(ctx) // may be the last fast probe or the first slow one; settle
	if n := probes(5 * time.Second); n != 0 {
		t.Errorf("%d probes 5 s after the window ended", n)
	}
	if n := probes(55 * time.Second); n != 1 {
		t.Errorf("%d probes after the slow interval", n)
	}
}

// The wake turns the host online: the next fast probe flips the sensor.
func TestWakeFlipsOnlineQuickly(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close() // down
	th := start(t, devicesCfg(t, 600, "PC;aa:bb:cc:dd:ee:ff;127.0.0.1;;;"+itoa(port)), "de")
	ctx := context.Background()
	th.tick(ctx)
	if err := th.Command(ctx, "wol-aabbccddeeff/wake", "press", nil); err != nil {
		t.Fatal(err)
	}
	up, err := net.Listen("tcp", "127.0.0.1:"+itoa(port)) // the machine boots
	if err != nil {
		t.Skipf("port taken: %v", err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	th.clock.Add(5 * time.Second)
	th.tick(ctx)
	if r, _ := th.out.state("wol-aabbccddeeff/online"); r.rep["on"] != true {
		t.Errorf("state = %+v", r)
	}
}

func TestCommandErrors(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "PC;aa:bb:cc:dd:ee:ff"), "de")
	ctx := context.Background()
	if err := th.Command(ctx, "wol-aabbccddeeff/wake", "turn_on", nil); err == nil {
		t.Error("turn_on accepted")
	}
	if err := th.Command(ctx, "wol-aabbccddeeff/mac", "press", nil); err == nil {
		t.Error("press on the MAC sensor accepted")
	}
	if err := th.Command(ctx, "wol-000000000001/wake", "press", nil); err == nil {
		t.Error("press on an unknown device accepted")
	}
	if err := th.Command(ctx, "wol-aabbccddeeff/wake", "press", nil); err != nil {
		t.Errorf("press: %v", err)
	}
}

func TestWakeFailureWarnsOncePerChange(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "PC;aa:bb:cc:dd:ee:ff"), "de")
	th.handler.snd = sender{target: "127.0.0.1:0"} // port 0 cannot be sent to
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		err := th.Command(ctx, "wol-aabbccddeeff/wake", "press", nil)
		var pe *pluginsdk.Error
		if err == nil || !asErr(err, &pe) || pe.Code != "send_failed" {
			t.Fatalf("err = %v", err)
		}
	}
	if w := th.out.logged("warn"); len(w) != 1 || !strings.Contains(w[0], "PC (aa:bb:cc:dd:ee:ff)") {
		t.Errorf("warnings = %q", w)
	}
	// Recovery and a new failure warn again.
	addr, _ := udpListener(t)
	th.handler.snd = sender{target: addr, gap: time.Millisecond}
	if err := th.Command(ctx, "wol-aabbccddeeff/wake", "press", nil); err != nil {
		t.Fatal(err)
	}
	th.handler.snd = sender{target: "127.0.0.1:0"}
	_ = th.Command(ctx, "wol-aabbccddeeff/wake", "press", nil)
	if w := th.out.logged("warn"); len(w) != 2 {
		t.Errorf("warnings = %q", w)
	}
}

func TestConfigChangedAddRemoveRename(t *testing.T) {
	port := closedPort(t)
	h := itoa(port)
	th := start(t, devicesCfg(t, 30,
		"A;aa:aa:aa:aa:aa:aa;127.0.0.1;;;"+h,
		"B;bb:bb:bb:bb:bb:bb;127.0.0.1;;;"+h), "de")
	ctx := context.Background()
	th.tick(ctx)
	if r, _ := th.out.state("wol-aaaaaaaaaaaa/online"); r.rep["on"] != false {
		t.Fatalf("A = %+v", r)
	}
	th.out.mu.Lock()
	th.out.upserts = nil
	th.out.mu.Unlock()

	// B is removed, C is added, A is renamed (same MAC, new name).
	err := th.ConfigChanged(ctx, devicesCfg(t, 30,
		"A neu;AA-AA-AA-AA-AA-AA;127.0.0.1;;;"+h,
		"C;cc:cc:cc:cc:cc:cc"))
	if err != nil {
		t.Fatal(err)
	}
	if got := th.out.removes; len(got) != 1 || got[0] != "wol-bbbbbbbbbbbb" {
		t.Errorf("removes = %v", got)
	}
	if _, ok := th.out.devices["wol-bbbbbbbbbbbb"]; ok {
		t.Error("B still reported")
	}
	if d := th.out.devices["wol-aaaaaaaaaaaa"]; d.Name != "A neu" {
		t.Errorf("A = %+v", d)
	}
	if d, ok := th.out.devices["wol-cccccccccccc"]; !ok || d.Name != "C" {
		t.Errorf("C = %+v", d)
	}
	// The rename kept the known state (online sensor still offline, not unknown).
	if r, _ := th.out.state("wol-aaaaaaaaaaaa/online"); r.avail != pluginsdk.Available || r.rep["on"] != false {
		t.Errorf("A after rename = %+v", r)
	}
	// A removed device is not probed any more.
	n := th.dials.Load()
	th.clock.Add(time.Hour)
	th.tick(ctx)
	if th.dials.Load()-n != 1 { // only A has a host
		t.Errorf("%d probes after the change, want 1", th.dials.Load()-n)
	}
	// An unchanged config reports nothing.
	th.out.mu.Lock()
	th.out.upserts = nil
	th.out.mu.Unlock()
	if err := th.ConfigChanged(ctx, devicesCfg(t, 30, "A neu;AA-AA-AA-AA-AA-AA;127.0.0.1;;;"+h, "C;cc:cc:cc:cc:cc:cc")); err != nil {
		t.Fatal(err)
	}
	if len(th.out.upserts) != 0 || len(th.out.removes) != 1 {
		t.Errorf("unchanged config: upserts %v, removes %v", th.out.upserts, th.out.removes)
	}
	// Removing the host drops the online sensor.
	if err := th.ConfigChanged(ctx, devicesCfg(t, 30, "A neu;AA-AA-AA-AA-AA-AA", "C;cc:cc:cc:cc:cc:cc")); err != nil {
		t.Fatal(err)
	}
	if _, ok := capKeys(th.out.devices["wol-aaaaaaaaaaaa"])["online"]; ok {
		t.Error("online sensor kept without a host")
	}
	// All entries removed.
	if err := th.ConfigChanged(ctx, devicesCfg(t, 30)); err != nil {
		t.Fatal(err)
	}
	if len(th.out.devices) != 0 {
		t.Errorf("devices left: %v", th.out.devices)
	}
}

func TestConfigChangedInvalidKeepsRunning(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "A;aa:aa:aa:aa:aa:aa"), "de")
	if err := th.ConfigChanged(context.Background(), devicesCfg(t, 30, "A;aa:aa:aa:aa:aa:aa", "B;oops")); err == nil {
		t.Error("invalid config accepted")
	}
	if len(th.out.devices) != 1 || len(th.out.removes) != 0 {
		t.Errorf("devices = %v, removes = %v", th.out.devices, th.out.removes)
	}
}

func TestPollIntervalChangesLive(t *testing.T) {
	port := closedPort(t)
	line := "PC;aa:bb:cc:dd:ee:ff;127.0.0.1;;;" + itoa(port)
	th := start(t, devicesCfg(t, 3600, line), "de")
	ctx := context.Background()
	th.tick(ctx)
	if err := th.ConfigChanged(ctx, devicesCfg(t, 10, line)); err != nil {
		t.Fatal(err)
	}
	n := th.dials.Load()
	th.clock.Add(10 * time.Second)
	th.tick(ctx)
	if th.dials.Load()-n != 1 {
		t.Errorf("%d probes after the shorter interval", th.dials.Load()-n)
	}
}

func TestProbesDoNotRunWithoutHost(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "PC;aa:bb:cc:dd:ee:ff"), "de")
	th.tick(context.Background())
	if th.dials.Load() != 0 {
		t.Error("probed a device without a host")
	}
}

func TestCancelledProbeReportsNothing(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "PC;aa:bb:cc:dd:ee:ff;127.0.0.1;;;"+itoa(closedPort(t))), "de")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	th.tick(ctx)
	if r, _ := th.out.state("wol-aabbccddeeff/online"); r.avail != pluginsdk.Unknown {
		t.Errorf("state after a cancelled probe = %+v", r)
	}
}

// The loop probes on its own and stops with the context.
func TestLoopRunsAndStops(t *testing.T) {
	port := tcpListener(t)
	th := &testHandler{handler: &handler{}, out: newSink()}
	th.handler.tickEvery = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	if err := th.handler.start(ctx, th.out, devicesCfg(t, 30, "PC;aa:bb:cc:dd:ee:ff;127.0.0.1;;;"+itoa(port))); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if r, _ := th.out.state("wol-aabbccddeeff/online"); r.rep["on"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the loop did not probe")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
}

func TestActionAndSnapshotUnsupported(t *testing.T) {
	h := &handler{}
	if _, err := h.Action(context.Background(), "x", nil); err == nil {
		t.Error("action accepted")
	}
	if _, _, err := h.Snapshot(context.Background(), "x"); err == nil {
		t.Error("snapshot accepted")
	}
}
