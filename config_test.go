package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func cfgJSON(t *testing.T, devices []string, poll any) json.RawMessage {
	t.Helper()
	m := map[string]any{"devices": devices}
	if poll != nil {
		m["poll_seconds"] = poll
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseConfigDefaults(t *testing.T) {
	c, err := parseConfig(cfgJSON(t, []string{"NAS;AA-BB-CC-DD-EE-FF"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := deviceSpec{Name: "NAS", MAC: "aa:bb:cc:dd:ee:ff", Broadcast: "255.255.255.255", Port: 9}
	if len(c.Devices) != 1 || c.Devices[0] != want || c.PollSeconds != 30 {
		t.Errorf("config = %+v", c)
	}
	if got := c.Devices[0].id(); got != "wol-aabbccddeeff" {
		t.Errorf("id = %q", got)
	}
	for _, raw := range []string{"", "{}", `{"devices":[]}`} {
		c, err := parseConfig(json.RawMessage(raw))
		if err != nil || len(c.Devices) != 0 || c.PollSeconds != 30 {
			t.Errorf("parseConfig(%q) = %+v, %v", raw, c, err)
		}
	}
}

func TestParseConfigFull(t *testing.T) {
	c, err := parseConfig(cfgJSON(t, []string{
		" Büro-PC ; aabbccddeeff ; pc.lan ; 192.168.1.255 ; 7 ; 3389 ",
		"", // empty lines are ignored
		"Server;11:22:33:44:55:66;10.0.0.5;;;",
		"NoHost;11:22:33:44:55:77;;10.0.0.255",
	}, 60))
	if err != nil {
		t.Fatal(err)
	}
	want := []deviceSpec{
		{Name: "Büro-PC", MAC: "aa:bb:cc:dd:ee:ff", Broadcast: "192.168.1.255", Port: 7, Host: "pc.lan", CheckPort: 3389},
		{Name: "Server", MAC: "11:22:33:44:55:66", Broadcast: "255.255.255.255", Port: 9, Host: "10.0.0.5"},
		{Name: "NoHost", MAC: "11:22:33:44:55:77", Broadcast: "10.0.0.255", Port: 9},
	}
	if len(c.Devices) != len(want) || c.PollSeconds != 60 {
		t.Fatalf("config = %+v", c)
	}
	for i := range want {
		if c.Devices[i] != want[i] {
			t.Errorf("device %d = %+v, want %+v", i, c.Devices[i], want[i])
		}
	}
}

func TestParseConfigInvalid(t *testing.T) {
	const mac = "aa:bb:cc:dd:ee:ff"
	for name, line := range map[string]string{
		"no mac":              "NAS",
		"empty name":          ";" + mac,
		"long name":           strings.Repeat("x", 65) + ";" + mac,
		"control char":        "NA\tS;" + mac,
		"bad mac":             "NAS;aa:bb:cc",
		"bad broadcast":       "NAS;" + mac + ";;300.1.1.1",
		"broadcast name":      "NAS;" + mac + ";;router.lan",
		"broadcast v6":        "NAS;" + mac + ";;ff02::1",
		"broadcast v4in6":     "NAS;" + mac + ";;::ffff:192.168.1.255",
		"port 8":              "NAS;" + mac + ";;;8",
		"port text":           "NAS;" + mac + ";;;nine",
		"port 0":              "NAS;" + mac + ";;;0",
		"check port 0":        "NAS;" + mac + ";h;;;0",
		"check port 65536":    "NAS;" + mac + ";h;;;65536",
		"check port text":     "NAS;" + mac + ";h;;;ssh",
		"check port no host":  "NAS;" + mac + ";;;;22",
		"bad host":            "NAS;" + mac + ";bad host",
		"host url":            "NAS;" + mac + ";http://nas",
		"host with port":      "NAS;" + mac + ";nas:22",
		"host leading hyphen": "NAS;" + mac + ";-nas",
		"too many fields":     "NAS;" + mac + ";h;;9;22;extra",
	} {
		if _, err := parseConfig(cfgJSON(t, []string{line}, nil)); err == nil {
			t.Errorf("%s: %q accepted", name, line)
		}
	}
}

func TestParseConfigDuplicateMAC(t *testing.T) {
	_, err := parseConfig(cfgJSON(t, []string{"A;aa:bb:cc:dd:ee:ff", "B;AA-BB-CC-DD-EE-FF"}, nil))
	if err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("err = %v", err)
	}
	// Equal names are fine, equal MACs are not.
	if _, err := parseConfig(cfgJSON(t, []string{"A;aa:bb:cc:dd:ee:ff", "A;aa:bb:cc:dd:ee:00"}, nil)); err != nil {
		t.Errorf("duplicate name: %v", err)
	}
}

func TestParseConfigPoll(t *testing.T) {
	for _, p := range []int{10, 30, 3600} {
		if c, err := parseConfig(cfgJSON(t, nil, p)); err != nil || c.PollSeconds != p {
			t.Errorf("poll %d: %+v, %v", p, c, err)
		}
	}
	for _, p := range []int{-1, 0, 9, 3601} {
		if _, err := parseConfig(cfgJSON(t, nil, p)); err == nil {
			t.Errorf("poll %d accepted", p)
		}
	}
}

func TestParseConfigShape(t *testing.T) {
	for _, raw := range []string{`[]`, `{"devices":"x"}`, `{"devices":[{"name":"a"}]}`, `{"poll_seconds":"30"}`, `nonsense`} {
		if _, err := parseConfig(json.RawMessage(raw)); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
	many := make([]string, maxDevices+1)
	for i := range many {
		many[i] = "d;02:00:00:00:00:" + string("0123456789abcdef"[i/16]) + string("0123456789abcdef"[i%16])
	}
	if _, err := parseConfig(cfgJSON(t, many, nil)); err == nil {
		t.Error("too many devices accepted")
	}
	if _, err := parseConfig(cfgJSON(t, many[:maxDevices], nil)); err != nil {
		t.Errorf("%d devices: %v", maxDevices, err)
	}
}

func TestNames(t *testing.T) {
	for _, c := range []struct{ locale, key, want string }{
		{"de", "wake", "Einschalten"}, {"de", "online", "Online"}, {"de", "mac", "MAC-Adresse"},
		{"en", "wake", "Wake"}, {"en", "online", "Online"}, {"en", "mac", "MAC address"},
		{"en-GB", "wake", "Wake"}, {"EN_us", "mac", "MAC address"},
		{"", "wake", "Einschalten"}, {"fr", "wake", "Einschalten"}, {"de-DE", "mac", "MAC-Adresse"},
	} {
		if got := text(c.locale, c.key); got != c.want {
			t.Errorf("text(%q, %q) = %q, want %q", c.locale, c.key, got, c.want)
		}
	}
}
