package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func errCode(code, msg string) error { return pluginsdk.Errorf(code, "%s", msg) }
func errArgs(msg string) error       { return errCode("invalid_args", msg) }

// jsonUnmarshalStrict decodes an object and rejects unknown fields.
func jsonUnmarshalStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Action implements the plugin actions of the UI pages (all admin-only, see
// plugin.yaml): status, list, add, remove, wake, discover, lookup.
func (h *handler) Action(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	var (
		res any
		err error
	)
	switch action {
	case "status":
		res = h.actionStatus()
	case "list":
		res = h.actionList()
	case "add":
		res, err = h.actionAdd(payload)
	case "remove":
		res, err = h.actionRemove(payload)
	case "wake":
		res, err = h.actionWake(ctx, payload)
	case "discover":
		res, err = h.actionDiscover(ctx, payload)
	case "lookup":
		res, err = h.actionLookup(ctx, payload)
	default:
		return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// flexString reads a JSON string or number as text, so a form may send
// "9" or 9.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("not a string or number")
	}
	*f = flexString(n.String())
	return nil
}

// addPayload is the payload of the add action.
type addPayload struct {
	Name      string     `json:"name"`
	MAC       string     `json:"mac"`
	Host      string     `json:"host"`
	Broadcast string     `json:"broadcast"`
	Port      flexString `json:"port"`
	CheckPort flexString `json:"check_port"`
}

// specFromAdd validates a payload with the rules of configuration lines.
func specFromAdd(payload json.RawMessage) (deviceSpec, error) {
	var in addPayload
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if len(bytes.TrimSpace(payload)) == 0 || dec.Decode(&in) != nil {
		return deviceSpec{}, pluginsdk.Errorf("invalid_args", "payload must be an object with name, mac, host, broadcast, port, check_port")
	}
	return specFromFields(strings.TrimSpace(in.Name), in.MAC, in.Host, in.Broadcast, string(in.Port), string(in.CheckPort))
}

func specFromFields(name, mac, host, broadcast, port, checkPort string) (deviceSpec, error) {
	parse := func(s string, bad error) (*int, error) {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return nil, bad
		}
		return &n, nil
	}
	p, err := parse(port, errPort)
	if err == nil {
		var c *int
		if c, err = parse(checkPort, errCheckPort); err == nil {
			var d deviceSpec
			d, err = buildSpec(name, mac, strings.TrimSpace(host), strings.TrimSpace(broadcast), p, c)
			if err == nil {
				return d, nil
			}
		}
	}
	return deviceSpec{}, pluginsdk.Errorf("invalid_args", "%v", err)
}

// listItem is one computer in the answers of list and add.
type listItem struct {
	Name      string `json:"name"`
	MAC       string `json:"mac"`
	Host      string `json:"host"`
	Broadcast string `json:"broadcast"`
	Port      int    `json:"port"`
	CheckPort int    `json:"check_port"`
	Source    string `json:"source"` // "config" or "ui"
	Online    *bool  `json:"online"` // null: no host or not probed yet
}

func (h *handler) itemLocked(e *entry) listItem {
	d := e.spec
	it := listItem{Name: d.Name, MAC: d.MAC, Host: d.Host, Broadcast: d.Broadcast, Port: d.Port, CheckPort: d.CheckPort, Source: "ui"}
	if h.inConfig(d.MAC) {
		it.Source = "config"
	}
	if d.Host != "" && e.known {
		on := e.online
		it.Online = &on
	}
	return it
}

func (h *handler) inConfig(mac string) bool {
	return slices.ContainsFunc(h.cfg.Devices, func(d deviceSpec) bool { return d.MAC == mac })
}

// actionList is {devices: [...], shadowed: [mac...]}, devices sorted by
// name (case-insensitive), then MAC.
func (h *handler) actionList() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	items := make([]listItem, 0, len(h.entries))
	for _, e := range h.entries {
		items = append(items, h.itemLocked(e))
	}
	slices.SortFunc(items, func(a, b listItem) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.MAC, b.MAC)
	})
	return map[string]any{"devices": items, "shadowed": nonNil(h.shadowed)}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// actionStatus is {devices, from_config, from_ui, shadowed: [mac...], storage}.
func (h *handler) actionStatus() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return map[string]any{"devices": len(h.entries), "from_config": len(h.cfg.Devices),
		"from_ui": len(h.ui) - len(h.shadowed), "shadowed": nonNil(h.shadowed), "storage": h.dataDir != ""}
}

// actionAdd validates and stores a computer and announces its device.
func (h *handler) actionAdd(payload json.RawMessage) (any, error) {
	d, err := specFromAdd(payload)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.out == nil {
		return nil, pluginsdk.ErrUnavailable
	}
	if h.dataDir == "" {
		return nil, pluginsdk.Errorf("storage_failed", "the plugin has no data directory")
	}
	if _, dup := h.entries[d.id()]; dup || slices.ContainsFunc(h.ui, func(x deviceSpec) bool { return x.MAC == d.MAC }) {
		return nil, pluginsdk.Errorf("duplicate", "a computer with MAC address %s already exists", d.MAC)
	}
	if len(h.entries) >= maxDevices {
		return nil, pluginsdk.Errorf("too_many", "at most %d computers", maxDevices)
	}
	next := append(slices.Clone(h.ui), d)
	if err := (store{h.dataDir}).save(next); err != nil {
		return nil, pluginsdk.Errorf("storage_failed", "saving the computer failed")
	}
	h.ui = next
	h.reconcile()
	h.out.Logf("info", "added %s (%s)", d.Name, d.MAC)
	return h.itemLocked(h.entries[d.id()]), nil
}

type macPayload struct {
	MAC string `json:"mac"`
}

func parseMACPayload(payload json.RawMessage) (string, error) {
	var in macPayload
	if json.Unmarshal(payload, &in) != nil {
		return "", pluginsdk.Errorf("invalid_args", "payload must be an object with mac")
	}
	_, mac, err := parseMAC(in.MAC)
	if err != nil {
		return "", pluginsdk.Errorf("invalid_args", "%v", err)
	}
	return mac, nil
}

// actionRemove removes a computer added in the UI and withdraws its device.
// Computers from the configuration are removed there.
func (h *handler) actionRemove(payload json.RawMessage) (any, error) {
	mac, err := parseMACPayload(payload)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.out == nil {
		return nil, pluginsdk.ErrUnavailable
	}
	i := slices.IndexFunc(h.ui, func(d deviceSpec) bool { return d.MAC == mac })
	if i < 0 {
		if h.inConfig(mac) {
			return nil, pluginsdk.Errorf("in_config", "this computer comes from the plugin configuration: remove it there (in der Konfiguration entfernen)")
		}
		return nil, pluginsdk.Errorf("not_found", "no computer with MAC address %s", mac)
	}
	next := slices.Delete(slices.Clone(h.ui), i, i+1)
	if err := (store{h.dataDir}).save(next); err != nil {
		return nil, pluginsdk.Errorf("storage_failed", "saving the list failed")
	}
	name := h.ui[i].Name
	h.ui = next
	h.reconcile()
	h.out.Logf("info", "removed %s (%s)", name, mac)
	return map[string]any{"removed": true, "mac": mac}, nil
}

// actionWake sends the magic packets to the computer with the given MAC.
func (h *handler) actionWake(ctx context.Context, payload json.RawMessage) (any, error) {
	mac, err := parseMACPayload(payload)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	var e *entry
	for _, c := range h.entries {
		if c.spec.MAC == mac {
			e = c
			break
		}
	}
	h.mu.Unlock()
	if e == nil {
		return nil, pluginsdk.Errorf("not_found", "no computer with MAC address %s", mac)
	}
	if err := h.wake(ctx, e); err != nil {
		return nil, err
	}
	return map[string]any{"woken": true, "mac": mac}, nil
}
