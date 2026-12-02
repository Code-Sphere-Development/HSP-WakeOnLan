// Command plugin-wakeonlan wakes computers in the LAN with Wake-on-LAN magic
// packets and shows whether they are online (see plugin/plugin.yaml).
package main

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	fastWindow = 2 * time.Minute // after a wake: probe often for this long …
	fastEvery  = 5 * time.Second // … every this long
	loopEvery  = time.Second     // how often the loop looks for due probes
)

// sink is what the handler reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	RemoveDevice(extID string) error
	State(extCapID string, avail pluginsdk.Availability, reported any) error
	Logf(level, format string, args ...any)
}

// entry is a configured device with what is known about it.
type entry struct {
	spec       deviceSpec
	known      bool // a probe has finished
	online     bool
	next       time.Time // next probe
	fastUntil  time.Time // probe every fastEvery until then
	wakeFailed bool      // the last wake failed (a warning is logged once per change)
}

type handler struct {
	mu       sync.Mutex
	out      sink
	ctx      context.Context
	locale   string            // system language from Welcome ("" means German)
	cfg      config            // from the plugin configuration
	ui       []deviceSpec      // added in the UI (devices.json)
	dataDir  string            // data directory, "" without storage
	shadowed []string          // MACs of UI entries hidden by a configuration line
	entries  map[string]*entry // merged list by device ID

	// Seams (zero values select the real ones).
	snd         sender
	pr          prober
	nb          neighbourSource             // neighbour table, nil: the OS's
	ifaces      func() ([]ifaceInfo, error) // interfaces, nil: the system's
	dial        dialFunc                    // sweep dialer, nil: net.Dialer
	reverse     lookupFunc                  // reverse DNS, nil: the default resolver
	sweepBudget time.Duration               // instead of sweepBudget
	scanMu      sync.Mutex                  // one search at a time
	now         func() time.Time
	tickEvery   time.Duration // instead of loopEvery
	manual      bool          // no loop: tests call tick themselves
}

func main() { pluginsdk.Run("wakeonlan", &handler{}) }

func (h *handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	if h.dataDir == "" {
		h.dataDir = os.Getenv(pluginsdk.EnvData)
	}
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once; the first probes happen in the loop. Without a
// valid configuration no device is reported.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	h.entries = map[string]*entry{}
	h.mu.Unlock()
	h.loadUI()
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "Wake on LAN plugin configuration invalid: %v", err)
		cfg = config{PollSeconds: defaultPollSeconds} // computers added in the UI still work
	}
	h.apply(cfg)
	if !h.manual {
		go h.loop(ctx)
	}
	return nil
}

// ConfigChanged applies a new configuration live. An invalid one is
// rejected and the running configuration stays.
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		return err
	}
	h.apply(cfg)
	return nil
}

// loadUI reads the computers added in the UI.
func (h *handler) loadUI() {
	specs, skipped, err := store{h.dataDir}.load()
	h.mu.Lock()
	h.ui = specs
	h.mu.Unlock()
	if err != nil {
		h.out.Logf("warn", "reading the computers added in the UI failed: %v", err)
	}
	for _, s := range skipped {
		h.out.Logf("warn", "skipped a stored computer, %s", s)
	}
}

// apply makes cfg the current configuration and reconciles the devices.
func (h *handler) apply(cfg config) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg = cfg
	h.reconcile()
}

// merged is the configuration lines followed by the UI entries; a UI entry
// whose MAC is also in the configuration is shadowed (the line wins).
func (h *handler) merged() (specs []deviceSpec, shadowed []string) {
	inCfg := map[string]bool{}
	for _, d := range h.cfg.Devices {
		inCfg[d.MAC] = true
		specs = append(specs, d)
	}
	for _, d := range h.ui {
		if inCfg[d.MAC] {
			shadowed = append(shadowed, d.MAC)
			continue
		}
		specs = append(specs, d)
	}
	return specs, shadowed
}

// reconcile makes the reported devices match merged(): devices no longer
// listed are removed, new and changed ones reported, unchanged ones keep
// their state. The caller holds h.mu.
func (h *handler) reconcile() {
	now := h.clock()
	specs, shadowed := h.merged()
	h.shadowed = shadowed
	next := make(map[string]*entry, len(specs))
	var upsert []*entry
	for _, d := range specs {
		id := d.id()
		e := h.entries[id]
		switch {
		case e == nil:
			e = &entry{spec: d, next: now}
			upsert = append(upsert, e)
		case e.spec != d:
			if e.spec.Host != d.Host || e.spec.CheckPort != d.CheckPort {
				e.known, e.online, e.next = false, false, now
			}
			e.spec = d
			upsert = append(upsert, e)
		}
		if limit := now.Add(h.cfg.pollEvery()); e.next.After(limit) {
			e.next = limit
		}
		next[id] = e
	}
	var gone []string
	for id := range h.entries {
		if _, ok := next[id]; !ok {
			gone = append(gone, id)
		}
	}
	sort.Strings(gone)
	h.entries = next
	for _, id := range gone {
		if err := h.out.RemoveDevice(id); err != nil {
			h.out.Logf("warn", "removing a device failed: %v", err)
		}
	}
	for _, e := range upsert {
		h.report(e)
	}
}

// report sends the device of e with all its capabilities and their states.
// The caller holds h.mu.
func (h *handler) report(e *entry) {
	d := e.spec
	id := d.id()
	if err := h.out.UpsertDevice(h.device(d)); err != nil {
		h.out.Logf("warn", "reporting %s (%s) failed: %v", d.Name, d.MAC, err)
		return
	}
	_ = h.out.State(id+"/mac", pluginsdk.Available, map[string]any{"value": d.MAC})
	if d.Host != "" {
		h.reportOnline(e)
	}
}

func (h *handler) reportOnline(e *entry) {
	id := e.spec.id() + "/online"
	if !e.known {
		_ = h.out.State(id, pluginsdk.Unknown, nil)
		return
	}
	_ = h.out.State(id, pluginsdk.Available, map[string]any{"on": e.online})
}

func (h *handler) device(d deviceSpec) pluginsdk.Device {
	id := d.id()
	caps := []pluginsdk.Capability{
		{ExternalID: id + "/wake", Key: "wake", Name: text(h.locale, "wake"), Type: pluginsdk.TypeButton},
	}
	if d.Host != "" {
		caps = append(caps, pluginsdk.Capability{ExternalID: id + "/online", Key: "online", Name: text(h.locale, "online"),
			Type: pluginsdk.TypeBinarySensor, DisplayHint: "connectivity"})
	}
	caps = append(caps, pluginsdk.Capability{ExternalID: id + "/mac", Key: "mac", Name: text(h.locale, "mac"),
		Type: pluginsdk.TypeSensor, Diagnostic: true})
	return pluginsdk.Device{
		ExternalID: id, Name: d.Name, Model: "Wake on LAN",
		Identifiers:  []pluginsdk.Identifier{{Kind: "mac", Value: d.MAC}},
		Capabilities: caps,
	}
}

// loop probes due devices until ctx ends.
func (h *handler) loop(ctx context.Context) {
	every := h.tickEvery
	if every == 0 {
		every = loopEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.tick(ctx)
		}
	}
}

// tick probes every device with a host whose time has come and reports
// changes. It returns when all probes are done.
func (h *handler) tick(ctx context.Context) {
	type job struct {
		e    *entry
		spec deviceSpec
	}
	h.mu.Lock()
	now := h.clock()
	var jobs []job
	for _, e := range h.entries {
		if e.spec.Host != "" && !now.Before(e.next) {
			jobs = append(jobs, job{e, e.spec})
		}
	}
	h.mu.Unlock()
	if len(jobs) == 0 {
		return
	}
	results := make([]bool, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = h.pr.online(ctx, j.spec)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return // an interrupted probe says nothing
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now = h.clock()
	for i, j := range jobs {
		e := j.e
		if h.entries[e.spec.id()] != e {
			continue // removed meanwhile
		}
		if e.spec != j.spec {
			e.next = now // reconfigured meanwhile: probe again with the new settings
			continue
		}
		every := h.cfg.pollEvery()
		if now.Before(e.fastUntil) {
			every = fastEvery
		}
		e.next = now.Add(every)
		if e.known && e.online == results[i] {
			continue
		}
		wasKnown, was := e.known, e.online
		e.known, e.online = true, results[i]
		h.reportOnline(e)
		if wasKnown && was != e.online {
			state := "offline"
			if e.online {
				state = "online"
			}
			h.out.Logf("info", "%s (%s) is %s", e.spec.Name, e.spec.MAC, state)
		}
	}
}

// Command handles the wake button.
func (h *handler) Command(ctx context.Context, extCapID, name string, _ map[string]any) error {
	h.mu.Lock()
	var e *entry
	for _, c := range h.entries {
		if c.spec.id()+"/wake" == extCapID {
			e = c
			break
		}
	}
	h.mu.Unlock()
	if e == nil {
		return pluginsdk.Errorf("invalid_args", "unknown capability")
	}
	if name != "press" {
		return pluginsdk.Errorf("invalid_args", "capability takes only the command press")
	}
	return h.wake(ctx, e)
}

// wake sends three magic packets, then probes faster for two minutes.
func (h *handler) wake(ctx context.Context, e *entry) error {
	h.mu.Lock()
	spec := e.spec
	h.mu.Unlock()
	err := h.snd.wake(ctx, spec)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.entries[spec.id()] != e {
		return err // removed meanwhile
	}
	if err != nil {
		if !e.wakeFailed {
			h.out.Logf("warn", "waking %s (%s) failed: %v", spec.Name, spec.MAC, err)
		}
		e.wakeFailed = true
		return pluginsdk.Errorf("send_failed", "magic packet could not be sent: %v", err)
	}
	e.wakeFailed = false
	now := h.clock()
	e.fastUntil = now.Add(fastWindow)
	if limit := now.Add(fastEvery); e.next.After(limit) {
		e.next = limit
	}
	return nil
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the Wake on LAN plugin has no snapshots")
}
