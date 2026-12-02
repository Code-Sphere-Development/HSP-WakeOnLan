package main

import (
	"bytes"
	"testing"
)

func TestParseMAC(t *testing.T) {
	const want = "aa:bb:cc:dd:ee:ff"
	for _, in := range []string{"aa:bb:cc:dd:ee:ff", "AA:BB:CC:DD:EE:FF", "aa-bb-cc-dd-ee-ff", "AA-bb-Cc-dd-EE-ff",
		"aabbccddeeff", "AABBCCDDEEFF", "  aa:bb:cc:dd:ee:ff  "} {
		_, got, err := parseMAC(in)
		if err != nil || got != want {
			t.Errorf("parseMAC(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	mac, _, err := parseMAC("01:23:45:67:89:ab")
	if err != nil || mac != [6]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab} {
		t.Errorf("bytes = %x, %v", mac, err)
	}
	for _, in := range []string{"", "aa:bb:cc:dd:ee", "aa:bb:cc:dd:ee:ff:00", "aa:bb:cc:dd:ee:fg", "aabbccddeef",
		"aabbccddeeffaa", "aa:bb-cc:dd-ee:ff", "aa.bb.cc.dd.ee.ff", "aabb.ccdd.eeff", "a:b:c:d:e:f", "aa:bb:cc:dd:ee:f",
		"00:00:00:00:00:00", "ff:ff:ff:ff:ff:ff", "00-00-00-00-00-00", "gg:bb:cc:dd:ee:ff", "aa bb cc dd ee ff",
		"aa:bb:cc:dd\n:ee:ff", "ä:bb:cc:dd:ee:ff"} {
		if _, got, err := parseMAC(in); err == nil {
			t.Errorf("parseMAC(%q) = %q, want an error", in, got)
		}
	}
}

func TestMagicPacket(t *testing.T) {
	mac := [6]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab}
	p := magicPacket(mac)
	if len(p) != 102 {
		t.Fatalf("length %d, want 102", len(p))
	}
	if !bytes.Equal(p[:6], bytes.Repeat([]byte{0xff}, 6)) {
		t.Errorf("header = %x", p[:6])
	}
	if !bytes.Equal(p[6:], bytes.Repeat(mac[:], 16)) {
		t.Errorf("payload = %x", p[6:])
	}
}
