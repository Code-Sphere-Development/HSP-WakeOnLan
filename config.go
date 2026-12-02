package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// deviceSpec is one configured Wake-on-LAN target.
type deviceSpec struct {
	Name      string
	MAC       string // normalised: lower-case, colon separated
	Broadcast string // IPv4 address
	Port      int    // 7 or 9
	Host      string // hostname or IP for the online check, "" for none
	CheckPort int    // TCP port of the online check, 0: the default list
}

// id is the stable HomeSphere device ID, derived from the MAC address only
// so renaming a device keeps its history.
func (d deviceSpec) id() string { return "wol-" + strings.ReplaceAll(d.MAC, ":", "") }

// config is the plugin configuration (plugin/schema.json), defaults applied.
type config struct {
	Devices     []deviceSpec
	PollSeconds int
}

const (
	defaultBroadcast   = "255.255.255.255"
	defaultWakePort    = 9
	defaultPollSeconds = 30
	minPollSeconds     = 10
	maxPollSeconds     = 3600
	maxNameLen         = 64
	maxDevices         = 100
	maxHostLen         = 253
)

// parseConfig validates the configuration. "devices" is a list of lines
// "Name;MAC;Host;Broadcast;Port;CheckPort" (the core's configuration form
// edits lists of strings, not lists of objects). Errors name the line, never
// quote more of it than necessary.
func parseConfig(raw json.RawMessage) (config, error) {
	var in struct {
		Devices     []string `json:"devices"`
		PollSeconds *int     `json:"poll_seconds"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return config{}, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	c := config{PollSeconds: defaultPollSeconds}
	if p := in.PollSeconds; p != nil {
		if *p < minPollSeconds || *p > maxPollSeconds {
			return config{}, fmt.Errorf("configuration: poll_seconds must be between %d and %d", minPollSeconds, maxPollSeconds)
		}
		c.PollSeconds = *p
	}
	if len(in.Devices) > maxDevices {
		return config{}, fmt.Errorf("configuration: at most %d devices", maxDevices)
	}
	seen := map[string]int{}
	for i, line := range in.Devices {
		if strings.TrimSpace(line) == "" {
			continue
		}
		d, err := parseDeviceLine(line)
		if err != nil {
			return config{}, fmt.Errorf("configuration: device %d: %w", i+1, err)
		}
		if first, dup := seen[d.MAC]; dup {
			return config{}, fmt.Errorf("configuration: device %d: MAC address %s already used by device %d", i+1, d.MAC, first)
		}
		seen[d.MAC] = i + 1
		c.Devices = append(c.Devices, d)
	}
	return c, nil
}

func (c config) pollEvery() time.Duration { return time.Duration(c.PollSeconds) * time.Second }

// parseDeviceLine parses "Name;MAC[;Host[;Broadcast[;Port[;CheckPort]]]]";
// trailing and middle fields may be empty.
func parseDeviceLine(line string) (deviceSpec, error) {
	f := strings.Split(line, ";")
	if len(f) < 2 || len(f) > 6 {
		return deviceSpec{}, errors.New("expected Name;MAC;Host;Broadcast;Port;CheckPort (2 to 6 fields)")
	}
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	for len(f) < 6 {
		f = append(f, "")
	}
	var port, checkPort *int
	if f[4] != "" {
		p, err := strconv.Atoi(f[4])
		if err != nil {
			return deviceSpec{}, errPort
		}
		port = &p
	}
	if f[5] != "" {
		p, err := strconv.Atoi(f[5])
		if err != nil {
			return deviceSpec{}, errCheckPort
		}
		checkPort = &p
	}
	return buildSpec(f[0], f[1], f[2], f[3], port, checkPort)
}

var (
	errPort      = errors.New("port must be 7 or 9")
	errCheckPort = errors.New("check port must be between 1 and 65535")
)

// buildSpec validates the fields of one device, the single rule set for
// configuration lines, the add action and the stored list. Empty strings and
// nil numbers mean "not given" (defaults apply); the caller trims.
func buildSpec(name, mac, host, broadcast string, port, checkPort *int) (deviceSpec, error) {
	d := deviceSpec{Name: name, Broadcast: defaultBroadcast, Port: defaultWakePort}
	if err := checkName(d.Name); err != nil {
		return deviceSpec{}, err
	}
	var err error
	if _, d.MAC, err = parseMAC(mac); err != nil {
		return deviceSpec{}, err
	}
	if host != "" {
		if !validHost(host) {
			return deviceSpec{}, errors.New("invalid host (hostname or IP address)")
		}
		d.Host = host
	}
	if broadcast != "" {
		a, err := netip.ParseAddr(broadcast)
		if err != nil || !a.Is4() {
			return deviceSpec{}, errors.New("broadcast must be an IPv4 address")
		}
		d.Broadcast = a.String()
	}
	if port != nil {
		if *port != 7 && *port != 9 {
			return deviceSpec{}, errPort
		}
		d.Port = *port
	}
	if checkPort != nil {
		if *checkPort < 1 || *checkPort > 65535 {
			return deviceSpec{}, errCheckPort
		}
		if d.Host == "" {
			return deviceSpec{}, errors.New("check port needs a host")
		}
		d.CheckPort = *checkPort
	}
	return d, nil
}

func checkName(n string) error {
	if n == "" {
		return errors.New("name is required")
	}
	if utf8.RuneCountInString(n) > maxNameLen {
		return fmt.Errorf("name is longer than %d characters", maxNameLen)
	}
	for _, r := range n {
		if unicode.IsControl(r) {
			return errors.New("name contains control characters")
		}
	}
	return nil
}

// validHost accepts an IP address (either family, no zone) or an RFC 1123
// style hostname (underscores tolerated, as seen in home networks).
func validHost(h string) bool {
	if len(h) == 0 || len(h) > maxHostLen {
		return false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == ""
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}
