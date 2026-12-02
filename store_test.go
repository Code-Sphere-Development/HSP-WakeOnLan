package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data") // created on first save
	s := store{dir}
	if specs, skipped, err := s.load(); err != nil || len(specs) != 0 || len(skipped) != 0 {
		t.Fatalf("empty load = %v %v %v", specs, skipped, err)
	}
	in := []deviceSpec{
		{Name: "A", MAC: "aa:bb:cc:dd:ee:ff", Broadcast: "192.168.1.255", Port: 7, Host: "a.lan", CheckPort: 22},
		{Name: "B", MAC: "11:22:33:44:55:66", Broadcast: "255.255.255.255", Port: 9},
	}
	if err := s.save(in); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(s.path())
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", d.Mode().Perm())
	}
	out, skipped, err := s.load()
	if err != nil || len(skipped) != 0 || len(out) != 2 || out[0] != in[0] || out[1] != in[1] {
		t.Fatalf("load = %+v %v %v", out, skipped, err)
	}
	// Saving again replaces the file and leaves no temporary files.
	if err := s.save(in[:1]); err != nil {
		t.Fatal(err)
	}
	if out, _, _ := s.load(); len(out) != 1 {
		t.Errorf("after the second save: %+v", out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("%d files in the directory", len(entries))
	}
	// An empty list is valid.
	if err := s.save(nil); err != nil {
		t.Fatal(err)
	}
	if out, _, err := s.load(); err != nil || len(out) != 0 {
		t.Errorf("empty list: %v %v", out, err)
	}
}

func TestStoreLoadSkipsBadRecords(t *testing.T) {
	dir := t.TempDir()
	body := `{"devices":[
		{"name":"ok","mac":"AA-BB-CC-DD-EE-FF"},
		{"name":"","mac":"11:22:33:44:55:66"},
		{"name":"bad mac","mac":"nope"},
		{"name":"bad port","mac":"11:22:33:44:55:77","port":8},
		{"name":"repeat","mac":"aa:bb:cc:dd:ee:ff"},
		{"name":"check without host","mac":"11:22:33:44:55:88","check_port":22}
	]}`
	if err := os.WriteFile(filepath.Join(dir, storeFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	specs, skipped, err := store{dir}.load()
	if err != nil || len(specs) != 1 || specs[0].Name != "ok" || specs[0].MAC != "aa:bb:cc:dd:ee:ff" || len(skipped) != 5 {
		t.Fatalf("specs %+v, skipped %v, err %v", specs, skipped, err)
	}
	for _, s := range skipped {
		if strings.Contains(s, "nope") {
			t.Errorf("skipped line echoes a value: %q", s)
		}
	}
}

func TestStoreLoadCorruptFile(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, storeFile), []byte("{not json"), 0o600)
	if _, _, err := (store{dir}).load(); err == nil {
		t.Error("corrupt file accepted")
	}
	// The plugin still starts and warns.
	th := startIn(t, devicesCfg(t, 30, "A;aa:bb:cc:dd:ee:ff"), "de", dir)
	if len(th.out.logged("warn")) != 1 || len(th.out.devices) != 1 {
		t.Errorf("logs %q, devices %v", th.out.logs, th.out.devices)
	}
}

func TestStoreWithoutDirectory(t *testing.T) {
	if specs, _, err := (store{}).load(); err != nil || specs != nil {
		t.Errorf("load = %v %v", specs, err)
	}
	if err := (store{}).save(nil); err == nil {
		t.Error("save without a directory succeeded")
	}
}

// Invalid configuration at start: computers added in the UI still run.
func TestStartInvalidConfigKeepsUIDevices(t *testing.T) {
	dir := t.TempDir()
	_ = store{dir}.save([]deviceSpec{{Name: "UI", MAC: "aa:bb:cc:dd:ee:ff", Broadcast: "255.255.255.255", Port: 9}})
	th := startIn(t, devicesCfg(t, 30, "broken;nope"), "de", dir)
	if len(th.out.devices) != 1 || len(th.out.logged("warn")) != 1 {
		t.Errorf("devices %v, logs %q", th.out.devices, th.out.logs)
	}
}
