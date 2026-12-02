package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func act(t *testing.T, th *testHandler, action string, payload any) (json.RawMessage, error) {
	t.Helper()
	var raw json.RawMessage
	switch p := payload.(type) {
	case nil:
	case string:
		raw = json.RawMessage(p)
	default:
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		raw = b
	}
	return th.Action(context.Background(), action, raw)
}

func code(err error) string {
	var pe *pluginsdk.Error
	if asErr(err, &pe) {
		return pe.Code
	}
	return ""
}

func listOf(t *testing.T, th *testHandler) (items []listItem, shadowed []string) {
	t.Helper()
	raw, err := act(t, th, "list", nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Devices  []listItem `json:"devices"`
		Shadowed []string   `json:"shadowed"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Devices, out.Shadowed
}

func TestActionAddAnnouncesAndPersists(t *testing.T) {
	dir := t.TempDir()
	th := startIn(t, devicesCfg(t, 30), "de", dir)
	raw, err := act(t, th, "add", map[string]any{"name": " Büro-PC ", "mac": "AA-BB-CC-DD-EE-FF", "host": "pc.lan",
		"broadcast": "192.168.1.255", "port": 7, "check_port": "3389"})
	if err != nil {
		t.Fatal(err)
	}
	var it listItem
	if err := json.Unmarshal(raw, &it); err != nil {
		t.Fatal(err)
	}
	if it.Name != "Büro-PC" || it.MAC != "aa:bb:cc:dd:ee:ff" || it.Host != "pc.lan" || it.Broadcast != "192.168.1.255" ||
		it.Port != 7 || it.CheckPort != 3389 || it.Source != "ui" || it.Online != nil {
		t.Errorf("result = %+v", it)
	}
	// Announced at once, with all capabilities.
	d, ok := th.out.devices["wol-aabbccddeeff"]
	if !ok || d.Name != "Büro-PC" || len(d.Capabilities) != 3 {
		t.Fatalf("device = %+v, %v", d, ok)
	}
	if r, _ := th.out.state("wol-aabbccddeeff/mac"); r.rep["value"] != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("mac state = %+v", r)
	}
	// The wake button works for it.
	if err := th.Command(context.Background(), "wol-aabbccddeeff/wake", "press", nil); err != nil {
		t.Errorf("wake: %v", err)
	}

	// The file: 0600, valid JSON.
	path := filepath.Join(dir, "devices.json")
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	// A restart in the same directory finds it again.
	th2 := startIn(t, devicesCfg(t, 30), "de", dir)
	if d := th2.out.devices["wol-aabbccddeeff"]; d.Name != "Büro-PC" {
		t.Errorf("after restart: %+v", th2.out.devices)
	}
	items, _ := listOf(t, th2)
	if len(items) != 1 || items[0].Port != 7 || items[0].CheckPort != 3389 || items[0].Broadcast != "192.168.1.255" {
		t.Errorf("list after restart = %+v", items)
	}
	// No temporary files are left behind.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("directory has %d entries", len(entries))
	}
}

func TestActionAddDefaultsAndNumberForms(t *testing.T) {
	th := start(t, devicesCfg(t, 30), "de")
	raw, err := act(t, th, "add", `{"name":"PC","mac":"aabbccddeeff","port":"9","check_port":""}`)
	if err != nil {
		t.Fatal(err)
	}
	var it listItem
	_ = json.Unmarshal(raw, &it)
	if it.Broadcast != "255.255.255.255" || it.Port != 9 || it.CheckPort != 0 || it.Host != "" {
		t.Errorf("result = %+v", it)
	}
}

func TestActionAddValidation(t *testing.T) {
	th := start(t, devicesCfg(t, 30), "de")
	ok := func() map[string]any { return map[string]any{"name": "PC", "mac": "aa:bb:cc:dd:ee:ff"} }
	with := func(k string, v any) map[string]any { m := ok(); m[k] = v; return m }
	for name, payload := range map[string]any{
		"no payload":        nil,
		"not an object":     `[]`,
		"garbage":           `{`,
		"unknown field":     with("color", "red"),
		"long name":         with("name", strings.Repeat("x", 65)),
		"control in name":   with("name", "a\tb"),
		"no mac":            with("mac", ""),
		"bad mac":           with("mac", "aa:bb:cc"),
		"bad host":          with("host", "bad host"),
		"bad broadcast":     with("broadcast", "300.1.1.1"),
		"broadcast v6":      with("broadcast", "ff02::1"),
		"port 8":            with("port", 8),
		"port text":         with("port", "nine"),
		"port float":        with("port", 9.5),
		"port bool":         with("port", true),
		"check port 0":      map[string]any{"name": "PC", "mac": "aa:bb:cc:dd:ee:ff", "host": "h", "check_port": 0},
		"check port big":    map[string]any{"name": "PC", "mac": "aa:bb:cc:dd:ee:ff", "host": "h", "check_port": 65536},
		"check port text":   map[string]any{"name": "PC", "mac": "aa:bb:cc:dd:ee:ff", "host": "h", "check_port": "ssh"},
		"check port nohost": with("check_port", 22),
	} {
		if _, err := act(t, th, "add", payload); code(err) != "invalid_args" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if items, _ := listOf(t, th); len(items) != 0 || len(th.out.upserts) != 0 {
		t.Errorf("invalid adds changed something: %+v", items)
	}
	if _, err := os.Stat(filepath.Join(th.handler.dataDir, "devices.json")); err == nil {
		t.Error("devices.json written for invalid input")
	}
}

func TestActionAddDuplicates(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "Konfig;11:22:33:44:55:66"), "de")
	if _, err := act(t, th, "add", map[string]any{"name": "A", "mac": "aa:bb:cc:dd:ee:ff"}); err != nil {
		t.Fatal(err)
	}
	for _, mac := range []string{"AA-BB-CC-DD-EE-FF", "11:22:33:44:55:66"} { // UI duplicate, config duplicate
		_, err := act(t, th, "add", map[string]any{"name": "B", "mac": mac})
		if code(err) != "duplicate" || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("%s: err = %v", mac, err)
		}
	}
	if items, _ := listOf(t, th); len(items) != 2 {
		t.Errorf("items = %+v", items)
	}
}

func TestActionAddLimit(t *testing.T) {
	th := start(t, devicesCfg(t, 30), "de")
	for i := 0; i < maxDevices; i++ {
		mac := "02:00:00:00:00:" + string("0123456789abcdef"[i/16]) + string("0123456789abcdef"[i%16])
		if _, err := act(t, th, "add", map[string]any{"name": "d", "mac": mac}); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	if _, err := act(t, th, "add", map[string]any{"name": "d", "mac": "02:00:00:00:01:00"}); code(err) != "too_many" {
		t.Errorf("err = %v", err)
	}
}

func TestActionAddWithoutStorage(t *testing.T) {
	th := startIn(t, devicesCfg(t, 30), "de", "")
	if _, err := act(t, th, "add", map[string]any{"name": "A", "mac": "aa:bb:cc:dd:ee:ff"}); code(err) != "storage_failed" {
		t.Errorf("err = %v", err)
	}
	if len(th.out.devices) != 0 {
		t.Error("device announced although it could not be stored")
	}
}

func TestActionAddStorageFailureRollsBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(dir, nil, 0o600); err != nil { // a file where the directory should be
		t.Fatal(err)
	}
	th := startIn(t, devicesCfg(t, 30), "de", dir)
	if _, err := act(t, th, "add", map[string]any{"name": "A", "mac": "aa:bb:cc:dd:ee:ff"}); code(err) != "storage_failed" {
		t.Errorf("err = %v", err)
	}
	if items, _ := listOf(t, th); len(items) != 0 || len(th.out.devices) != 0 {
		t.Errorf("items = %+v", items)
	}
}

func TestMergeConfigWinsAndReportsShadowed(t *testing.T) {
	dir := t.TempDir()
	th := startIn(t, devicesCfg(t, 30), "de", dir)
	_, _ = act(t, th, "add", map[string]any{"name": "UI-Name", "mac": "aa:bb:cc:dd:ee:ff", "broadcast": "10.0.0.255"})
	_, _ = act(t, th, "add", map[string]any{"name": "Nur UI", "mac": "11:22:33:44:55:66"})
	// The same MAC now appears in the configuration.
	if err := th.ConfigChanged(context.Background(), devicesCfg(t, 30, "Konfig-Name;AA:BB:CC:DD:EE:FF")); err != nil {
		t.Fatal(err)
	}
	items, shadowed := listOf(t, th)
	if len(items) != 2 || len(shadowed) != 1 || shadowed[0] != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("items %+v, shadowed %v", items, shadowed)
	}
	byMAC := map[string]listItem{}
	for _, it := range items {
		byMAC[it.MAC] = it
	}
	if it := byMAC["aa:bb:cc:dd:ee:ff"]; it.Name != "Konfig-Name" || it.Source != "config" || it.Broadcast != "255.255.255.255" {
		t.Errorf("config line must win: %+v", it)
	}
	if d := th.out.devices["wol-aabbccddeeff"]; d.Name != "Konfig-Name" {
		t.Errorf("device = %+v", d)
	}
	var st map[string]any
	raw, _ := act(t, th, "status", nil)
	_ = json.Unmarshal(raw, &st)
	if st["devices"] != float64(2) || st["from_config"] != float64(1) || st["from_ui"] != float64(1) || st["storage"] != true ||
		len(st["shadowed"].([]any)) != 1 {
		t.Errorf("status = %v", st)
	}
	// The UI entry is kept in the file: when the config line goes, it is back.
	if err := th.ConfigChanged(context.Background(), devicesCfg(t, 30)); err != nil {
		t.Fatal(err)
	}
	items, shadowed = listOf(t, th)
	if len(items) != 2 || len(shadowed) != 0 {
		t.Fatalf("items %+v, shadowed %v", items, shadowed)
	}
	if d := th.out.devices["wol-aabbccddeeff"]; d.Name != "UI-Name" {
		t.Errorf("device after config line removal = %+v", d)
	}
}

func TestMergeConfigDevicesKeepWorking(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "Konfig;11:22:33:44:55:66"), "de")
	_, _ = act(t, th, "add", map[string]any{"name": "UI", "mac": "aa:bb:cc:dd:ee:ff"})
	if len(th.out.devices) != 2 {
		t.Errorf("devices = %v", th.out.upserts)
	}
	// A config change does not drop the UI entry.
	if err := th.ConfigChanged(context.Background(), devicesCfg(t, 30)); err != nil {
		t.Fatal(err)
	}
	if _, ok := th.out.devices["wol-aabbccddeeff"]; !ok || len(th.out.devices) != 1 {
		t.Errorf("devices = %v", th.out.devices)
	}
}

func TestActionListSortedByName(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "zebra;00:00:00:00:00:01", "Äpfel;00:00:00:00:00:02"), "de")
	for i, n := range []string{"beta", "Alpha", "alpha"} {
		_, _ = act(t, th, "add", map[string]any{"name": n, "mac": "02:00:00:00:00:0" + string(rune('1'+i))})
	}
	items, _ := listOf(t, th)
	var got []string
	for _, it := range items {
		got = append(got, it.Name+"/"+it.MAC[len(it.MAC)-2:])
	}
	// case-insensitive; equal names ordered by MAC
	want := []string{"Alpha/02", "alpha/03", "beta/01", "zebra/01", "Äpfel/02"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestActionRemoveSemantics(t *testing.T) {
	dir := t.TempDir()
	th := startIn(t, devicesCfg(t, 30, "Konfig;11:22:33:44:55:66"), "de", dir)
	_, _ = act(t, th, "add", map[string]any{"name": "UI", "mac": "aa:bb:cc:dd:ee:ff"})

	// Config entries cannot be removed here.
	_, err := act(t, th, "remove", map[string]any{"mac": "11-22-33-44-55-66"})
	if code(err) != "in_config" || !strings.Contains(err.Error(), "in der Konfiguration entfernen") {
		t.Errorf("config entry: %v", err)
	}
	if _, ok := th.out.devices["wol-112233445566"]; !ok {
		t.Error("config device withdrawn")
	}
	// Unknown and invalid.
	if _, err := act(t, th, "remove", map[string]any{"mac": "22:22:22:22:22:22"}); code(err) != "not_found" {
		t.Errorf("unknown: %v", err)
	}
	for _, p := range []any{nil, `{"mac":"nope"}`, `[]`, `{"mac":""}`} {
		if _, err := act(t, th, "remove", p); code(err) != "invalid_args" {
			t.Errorf("payload %v: %v", p, err)
		}
	}
	// UI entry: removed, device withdrawn, file updated.
	if _, err := act(t, th, "remove", map[string]any{"mac": "AABBCCDDEEFF"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := th.out.devices["wol-aabbccddeeff"]; ok || len(th.out.removes) != 1 || th.out.removes[0] != "wol-aabbccddeeff" {
		t.Errorf("devices %v, removes %v", th.out.devices, th.out.removes)
	}
	if items, _ := listOf(t, th); len(items) != 1 || items[0].Source != "config" {
		t.Errorf("items = %+v", items)
	}
	th2 := startIn(t, devicesCfg(t, 30), "de", dir)
	if len(th2.out.devices) != 0 {
		t.Errorf("removed entry came back after a restart: %v", th2.out.devices)
	}
	// Removing a shadowed UI entry keeps the config device.
	th3 := startIn(t, devicesCfg(t, 30), "de", t.TempDir())
	_, _ = act(t, th3, "add", map[string]any{"name": "UI", "mac": "aa:bb:cc:dd:ee:ff"})
	_ = th3.ConfigChanged(context.Background(), devicesCfg(t, 30, "Konfig;aa:bb:cc:dd:ee:ff"))
	// The stale UI entry can be removed; the configuration device stays.
	if _, err := act(t, th3, "remove", map[string]any{"mac": "aa:bb:cc:dd:ee:ff"}); err != nil {
		t.Fatal(err)
	}
	if d := th3.out.devices["wol-aabbccddeeff"]; d.Name != "Konfig" || len(th3.out.removes) != 0 {
		t.Errorf("device %+v, removes %v", d, th3.out.removes)
	}
	if _, shadowed := listOf(t, th3); len(shadowed) != 0 {
		t.Errorf("shadowed = %v", shadowed)
	}
	if _, err := act(t, th3, "remove", map[string]any{"mac": "aa:bb:cc:dd:ee:ff"}); code(err) != "in_config" {
		t.Errorf("second remove: %v", err)
	}
}

func TestActionWake(t *testing.T) {
	th := start(t, devicesCfg(t, 30, "Konfig;11:22:33:44:55:66", "Host;11:22:33:44:55:77;127.0.0.1;;;"+itoa(closedPort(t))), "de")
	if _, err := act(t, th, "wake", map[string]any{"mac": "11-22-33-44-55-66"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		p := <-th.packet
		if len(p) != 102 || p[6] != 0x11 {
			t.Errorf("packet %d = %x", i, p)
		}
	}
	if _, err := act(t, th, "wake", map[string]any{"mac": "22:22:22:22:22:22"}); code(err) != "not_found" {
		t.Errorf("unknown: %v", err)
	}
	if _, err := act(t, th, "wake", `{"mac":"x"}`); code(err) != "invalid_args" {
		t.Errorf("invalid: %v", err)
	}
	// A wake from the page opens the fast window like the button does.
	th.tick(context.Background())
	before := th.dials.Load()
	_, _ = act(t, th, "wake", map[string]any{"mac": "11:22:33:44:55:77"})
	th.clock.Add(5 * time.Second)
	th.tick(context.Background())
	if th.dials.Load() == before {
		t.Error("no fast probe after the wake action")
	}
}

func TestActionUnknown(t *testing.T) {
	th := start(t, devicesCfg(t, 30), "de")
	if _, err := act(t, th, "frobnicate", nil); code(err) != "unknown_action" {
		t.Errorf("err = %v", err)
	}
}

func TestActionListEmptyIsArrays(t *testing.T) {
	th := start(t, devicesCfg(t, 30), "de")
	raw, _ := act(t, th, "list", nil)
	if string(raw) != `{"devices":[],"shadowed":[]}` {
		t.Errorf("list = %s", raw)
	}
}

func TestActionOnlineInList(t *testing.T) {
	port := tcpListener(t)
	th := start(t, devicesCfg(t, 30, "Up;11:22:33:44:55:66;127.0.0.1;;;"+itoa(port), "NoHost;11:22:33:44:55:77"), "de")
	if items, _ := listOf(t, th); items[0].Online != nil || items[1].Online != nil {
		t.Errorf("before the first probe: %+v", items)
	}
	th.tick(context.Background())
	items, _ := listOf(t, th)
	if items[1].Name != "Up" || items[1].Online == nil || !*items[1].Online || items[0].Online != nil {
		t.Errorf("after the probe: %+v", items)
	}
}

// --- add with the MAC only -----------------------------------------------------------

type addRes struct {
	listItem
	HostSource string `json:"host_source"`
	NameSource string `json:"name_source"`
}

func addMAC(t *testing.T, th *testHandler, payload any) addRes {
	t.Helper()
	raw, err := act(t, th, "add", payload)
	if err != nil {
		t.Fatal(err)
	}
	var r addRes
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAddMACOnlyFoundInTable(t *testing.T) {
	src := &fakeSource{ns: []neighbour{nb("aa:bb:cc:dd:ee:ff", "192.168.178.20")}}
	th := discoverHandler(t, src)
	th.handler.reverse = func(_ context.Context, addr string) ([]string, error) {
		return []string{"NAS.fritz.box."}, nil
	}
	var dials atomic.Int32
	th.handler.dial = func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, errors.New("x") }
	r := addMAC(t, th, map[string]any{"mac": "AA-BB-CC-DD-EE-FF"})
	if r.Name != "NAS" || r.Host != "192.168.178.20" || r.MAC != "aa:bb:cc:dd:ee:ff" || r.HostSource != "table" || r.NameSource != "hostname" {
		t.Errorf("result = %+v", r)
	}
	if dials.Load() != 0 {
		t.Error("swept although the table had the MAC")
	}
	// With a host the device has the online sensor.
	if _, ok := capKeys(th.out.devices["wol-aabbccddeeff"])["online"]; !ok {
		t.Error("no online sensor although the IP was found")
	}
}

func TestAddMACOnlyFoundAfterSweep(t *testing.T) {
	src := &fakeSource{}
	th := discoverHandler(t, src)
	th.handler.ifaces = func() ([]ifaceInfo, error) {
		return []ifaceInfo{{Name: "eth0", Flags: net.FlagUp, Addrs: []netip.Prefix{pfx("192.168.1.5/24")}}}, nil
	}
	var dials atomic.Int32
	th.handler.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		if dials.Add(1) == 10 { // the sweep makes the OS learn the device
			src.mu.Lock()
			src.ns = []neighbour{nb("aa:bb:cc:dd:ee:ff", "192.168.1.40")}
			src.mu.Unlock()
		}
		return nil, errors.New("refused")
	}
	r := addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:ff"})
	if r.Host != "192.168.1.40" || r.HostSource != "sweep" || r.Name != "Rechner dd:ee:ff" || r.NameSource != "mac" {
		t.Errorf("result = %+v", r)
	}
	if dials.Load() != 253 {
		t.Errorf("%d dials, want one sweep of 253", dials.Load())
	}
}

func TestAddMACOnlyNotFound(t *testing.T) {
	th := discoverHandler(t, &fakeSource{})
	var dials atomic.Int32
	th.handler.ifaces = func() ([]ifaceInfo, error) {
		return []ifaceInfo{{Name: "eth0", Flags: net.FlagUp, Addrs: []netip.Prefix{pfx("192.168.1.5/24")}}}, nil
	}
	th.handler.dial = func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, errors.New("x") }
	r := addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:ff"})
	if r.Host != "" || r.HostSource != "none" || r.Name != "Rechner dd:ee:ff" {
		t.Errorf("result = %+v", r)
	}
	if dials.Load() != 253 {
		t.Errorf("%d dials, want exactly one sweep", dials.Load())
	}
	// Still added, without online sensor, and persisted.
	d, ok := th.out.devices["wol-aabbccddeeff"]
	if !ok || len(d.Capabilities) != 2 {
		t.Fatalf("device = %+v, %v", d, ok)
	}
	items, _ := listOf(t, th)
	if len(items) != 1 || items[0].Host != "" {
		t.Errorf("items = %+v", items)
	}
}

func TestAddNameAndHostFallbacks(t *testing.T) {
	src := &fakeSource{ns: []neighbour{nb("aa:bb:cc:dd:ee:01", "192.168.1.1"), nb("aa:bb:cc:dd:ee:02", "192.168.1.2")}}
	th := discoverHandler(t, src)
	// Name given: no reverse lookup decides, the name wins; host still comes from the table.
	r := addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:01", "name": " Mein PC "})
	if r.Name != "Mein PC" || r.NameSource != "given" || r.Host != "192.168.1.1" || r.HostSource != "table" {
		t.Errorf("given name: %+v", r)
	}
	// IP found but no reverse name: the MAC fallback.
	r = addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:02"})
	if r.Name != "Rechner dd:ee:02" || r.NameSource != "mac" || r.Host != "192.168.1.2" {
		t.Errorf("no reverse name: %+v", r)
	}
	// Host given: no table lookup, no sweep, host kept.
	src.mu.Lock()
	reads := src.n
	src.mu.Unlock()
	r = addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:03", "host": "pc.lan", "name": "X"})
	src.mu.Lock()
	after := src.n
	src.mu.Unlock()
	if r.Host != "pc.lan" || r.HostSource != "given" || after != reads {
		t.Errorf("given host: %+v (table read %d times)", r, after-reads)
	}
	// A reverse name with a long first label or odd characters falls back.
	th.handler.reverse = func(context.Context, string) ([]string, error) { return []string{"a_b.example."}, nil }
	src.mu.Lock()
	src.ns = append(src.ns, nb("aa:bb:cc:dd:ee:04", "192.168.1.4"))
	src.mu.Unlock()
	if r = addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:04"}); r.Name != "a_b" {
		t.Errorf("label = %+v", r)
	}
}

func TestAddMACOnlyErrors(t *testing.T) {
	th := discoverHandler(t, &fakeSource{})
	// An unreadable table is "not found", not an error.
	th.handler.nb = &fakeSource{err: errors.New("no table")}
	if r := addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:ff"}); r.HostSource != "none" {
		t.Errorf("result = %+v", r)
	}
	// Duplicates are caught before any network work.
	var dials atomic.Int32
	th.handler.dial = func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, errors.New("x") }
	if _, err := act(t, th, "add", map[string]any{"mac": "aa:bb:cc:dd:ee:ff"}); code(err) != "duplicate" || dials.Load() != 0 {
		t.Errorf("duplicate: %v (%d dials)", err, dials.Load())
	}
	// A check port needs a host: neither given nor found.
	if _, err := act(t, th, "add", map[string]any{"mac": "aa:bb:cc:dd:ee:01", "check_port": 22}); code(err) != "invalid_args" {
		t.Errorf("check port without host: %v", err)
	}
	// ... but it works when the host is found.
	th.handler.nb = &fakeSource{ns: []neighbour{nb("aa:bb:cc:dd:ee:02", "192.168.1.2")}}
	if r := addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:02", "check_port": 22}); r.CheckPort != 22 || r.Host != "192.168.1.2" {
		t.Errorf("check port with found host: %+v", r)
	}
	// Name too long is still rejected.
	if _, err := act(t, th, "add", map[string]any{"mac": "aa:bb:cc:dd:ee:03", "name": strings.Repeat("x", 65)}); code(err) != "invalid_args" {
		t.Errorf("long name: %v", err)
	}
}

// A search that is already running is not started a second time by add.
func TestAddSkipsSweepWhileSearching(t *testing.T) {
	th := discoverHandler(t, &fakeSource{})
	var dials atomic.Int32
	th.handler.ifaces = func() ([]ifaceInfo, error) {
		return []ifaceInfo{{Name: "eth0", Flags: net.FlagUp, Addrs: []netip.Prefix{pfx("192.168.1.5/24")}}}, nil
	}
	th.handler.dial = func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, errors.New("x") }
	th.handler.scanMu.Lock()
	r := addMAC(t, th, map[string]any{"mac": "aa:bb:cc:dd:ee:ff"})
	th.handler.scanMu.Unlock()
	if dials.Load() != 0 || r.HostSource != "none" {
		t.Errorf("%d dials, %+v", dials.Load(), r)
	}
}
