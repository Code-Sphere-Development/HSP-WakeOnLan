package main

import (
	"errors"
	"strings"
)

// errBadMAC is returned for anything that is not a unicast-looking MAC
// address in one of the accepted spellings.
var errBadMAC = errors.New("invalid MAC address (expected aa:bb:cc:dd:ee:ff, aa-bb-cc-dd-ee-ff or aabbccddeeff)")

// parseMAC accepts aa:bb:cc:dd:ee:ff, aa-bb-cc-dd-ee-ff and aabbccddeeff
// (any case; one separator kind per address) and returns the six bytes and
// the normalised lower-case colon form. The all-zero and the all-ones
// address are rejected: neither can be a wake target.
func parseMAC(s string) ([6]byte, string, error) {
	var mac [6]byte
	s = strings.TrimSpace(s)
	var digits string
	switch len(s) {
	case 12:
		digits = s
	case 17:
		sep := s[2]
		if sep != ':' && sep != '-' {
			return mac, "", errBadMAC
		}
		var b strings.Builder
		for i := 0; i < 6; i++ {
			if i > 0 && s[i*3-1] != sep {
				return mac, "", errBadMAC
			}
			b.WriteString(s[i*3 : i*3+2])
		}
		digits = b.String()
	default:
		return mac, "", errBadMAC
	}
	for i := 0; i < 6; i++ {
		hi, ok1 := hexVal(digits[2*i])
		lo, ok2 := hexVal(digits[2*i+1])
		if !ok1 || !ok2 {
			return mac, "", errBadMAC
		}
		mac[i] = hi<<4 | lo
	}
	if mac == ([6]byte{}) || mac == ([6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}) {
		return mac, "", errBadMAC
	}
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 0, 17)
	for i, b := range mac {
		if i > 0 {
			out = append(out, ':')
		}
		out = append(out, hexdigits[b>>4], hexdigits[b&0xf])
	}
	return mac, string(out), nil
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// magicPacket is the Wake-on-LAN payload: six 0xFF bytes followed by the MAC
// address sixteen times (102 bytes).
func magicPacket(mac [6]byte) []byte {
	p := make([]byte, 0, 6+16*6)
	for i := 0; i < 6; i++ {
		p = append(p, 0xff)
	}
	for i := 0; i < 16; i++ {
		p = append(p, mac[:]...)
	}
	return p
}
