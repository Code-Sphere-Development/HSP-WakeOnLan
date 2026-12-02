package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// storeFile is the name of the list of computers added in the UI, in the
// plugin's data directory.
const storeFile = "devices.json"

// storedDevice is one record of devices.json.
type storedDevice struct {
	Name      string `json:"name"`
	MAC       string `json:"mac"`
	Host      string `json:"host,omitempty"`
	Broadcast string `json:"broadcast,omitempty"`
	Port      int    `json:"port,omitempty"`
	CheckPort int    `json:"check_port,omitempty"`
}

type storedList struct {
	Devices []storedDevice `json:"devices"`
}

// store persists the devices added in the UI. A zero dir means no storage.
type store struct{ dir string }

func (s store) path() string { return filepath.Join(s.dir, storeFile) }

// load reads the list. A missing file is an empty list. Records that fail
// the same validation as configuration lines, and repeated MAC addresses,
// are skipped and reported in skipped (as "#<n>: reason", no values).
func (s store) load() (specs []deviceSpec, skipped []string, err error) {
	if s.dir == "" {
		return nil, nil, nil
	}
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var l storedList
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, nil, fmt.Errorf("%s is not valid JSON: %w", storeFile, err)
	}
	seen := map[string]bool{}
	for i, r := range l.Devices {
		var port, check *int
		if r.Port != 0 {
			port = &r.Port
		}
		if r.CheckPort != 0 {
			check = &r.CheckPort
		}
		d, err := buildSpec(r.Name, r.MAC, r.Host, r.Broadcast, port, check)
		if err == nil && seen[d.MAC] {
			err = errors.New("MAC address repeated")
		}
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("#%d: %v", i+1, err))
			continue
		}
		seen[d.MAC] = true
		specs = append(specs, d)
	}
	return specs, skipped, nil
}

// save writes the list atomically (temporary file in the same directory,
// synced, then renamed) with mode 0600.
func (s store) save(specs []deviceSpec) error {
	if s.dir == "" {
		return errors.New("no data directory")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	l := storedList{Devices: make([]storedDevice, 0, len(specs))}
	for _, d := range specs {
		l.Devices = append(l.Devices, storedDevice{Name: d.Name, MAC: d.MAC, Host: d.Host, Broadcast: d.Broadcast,
			Port: d.Port, CheckPort: d.CheckPort})
	}
	raw, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, storeFile+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path())
}
