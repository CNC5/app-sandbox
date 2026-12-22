package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"app-sandbox/internal/seal"
)

func TestBinding(t *testing.T) {
	s := New(t.TempDir(), t.TempDir(), "app", nil)
	if need, err := s.CheckBinding("p", "Paris", "net", false); !need || err != nil {
		t.Fatalf("unbound: %v %v", need, err)
	}
	if need, err := s.CheckBinding("p", "", "net", false); need || err != nil {
		t.Fatalf("unbound, unchecked: %v %v", need, err)
	}
	if err := s.Bind("p", "Paris", "Europe/Paris"); err != nil {
		t.Fatal(err)
	}
	if c := s.City("p"); c != "Paris" {
		t.Fatalf("City = %q", c)
	}
	for _, c := range []struct {
		city, net string
		rebind    bool
		need, err bool
	}{
		{"paris", "n", false, false, false},
		{"Rome", "n", false, false, true},
		{"Rome", "n", true, true, false},
		{"PARIS", "n", true, false, false},
		{"", "n", false, false, true},
		{"", "none", false, false, false},
	} {
		need, err := s.CheckBinding("p", c.city, c.net, c.rebind)
		if need != c.need || (err != nil) != c.err {
			t.Errorf("%+v: got %v %v", c, need, err)
		}
	}
}

func TestPrepare(t *testing.T) {
	s := New(t.TempDir(), t.TempDir(), "app", []Entry{{Dir, ".claude", ""}, {File, ".claude.json", "{}"}})
	if got := s.Describe(); got != "~/.claude/ ~/.claude.json" {
		t.Errorf("Describe = %q", got)
	}
	m, err := s.Prepare("default", "/home/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	d := s.Dir("default")
	want := []string{"-v", d + "/.claude:/home/sandbox/.claude", "-v", d + "/.claude.json:/home/sandbox/.claude.json"}
	if !slices.Equal(m, want) {
		t.Errorf("mounts = %q", m)
	}
	if b, _ := os.ReadFile(filepath.Join(d, ".claude.json")); string(b) != "{}\n" {
		t.Errorf("seed = %q", b)
	}
	if fi, _ := os.Stat(d); fi.Mode().Perm() != 0o700 {
		t.Errorf("profile mode %o", fi.Mode().Perm())
	}
	os.Remove(filepath.Join(d, ".claude.json"))
	os.Mkdir(filepath.Join(d, ".claude.json"), 0o700)
	if _, err := s.Prepare("default", "/home/sandbox"); err == nil {
		t.Error("directory in place of a file entry accepted")
	}
}

func TestSharedBinding(t *testing.T) {
	state := t.TempDir()
	a, b := New(state, t.TempDir(), "a", nil), New(state, t.TempDir(), "b", nil)
	if err := a.Bind("p", "Paris", "Europe/Paris"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.CheckBinding("p", "Rome", "n", false); err == nil {
		t.Error("another app's binding not honoured")
	}
	// A legacy per-app record is still read, and moved to the shared one when it matches.
	os.MkdirAll(filepath.Join(state, "bindings", "b"), 0o700)
	os.WriteFile(filepath.Join(state, "bindings", "b", "q"), []byte("city=Rome\n"), 0o600)
	if c := b.City("q"); c != "Rome" {
		t.Fatalf("legacy City = %q", c)
	}
	if need, err := b.CheckBinding("q", "Rome", "n", false); !need || err != nil {
		t.Errorf("legacy match: %v %v", need, err)
	}
	if _, err := b.CheckBinding("q", "Oslo", "n", false); err == nil {
		t.Error("legacy mismatch accepted")
	}
	b.Bind("q", "Rome", "Europe/Rome")
	if need, err := b.CheckBinding("q", "Rome", "n", false); need || err != nil {
		t.Errorf("after move: %v %v", need, err)
	}
	if c := a.City("q"); c != "Rome" {
		t.Errorf("shared City from a = %q", c)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(body string, mode os.FileMode) {
		os.MkdirAll(filepath.Join(dir, "profiles"), 0o700)
		os.WriteFile(ConfigPath(dir, "p"), []byte(body), 0o600)
		os.Chmod(ConfigPath(dir, "p"), mode)
	}
	if cfg, err := LoadConfig(dir, "p"); err != nil || cfg.Path != "" || cfg.Bridge != nil {
		t.Fatalf("missing: %+v %v", cfg, err)
	}
	write("# work\nbridge = br-nyc\nbridge-gateway-mode =\nallow = 203.0.113.0/24=New York # office\nallow=1.2.3.4 = Newark\n", 0o600)
	cfg, err := LoadConfig(dir, "p")
	if err != nil {
		t.Fatal(err)
	}
	if *cfg.Bridge != "br-nyc" || cfg.BridgeGatewayMode == nil || *cfg.BridgeGatewayMode != "" || cfg.BridgeSubnet != nil {
		t.Errorf("fields: %+v", cfg)
	}
	if len(cfg.Allowed) != 2 || cfg.Allowed[0].City != "New York" || cfg.Allowed[1].Match != "1.2.3.4" {
		t.Errorf("allowed: %v", cfg.Allowed)
	}
	for body, want := range map[string]string{
		"net = none\n":         "unknown key 'net'",
		"allow = 1.2.3.4\n":    "not in ip=city form",
		"bridge\n":             "key = value",
		"bridge =\n":           "empty bridge",
		"bridge=a\nbridge=b\n": "given twice",
	} {
		write(body, 0o600)
		if _, err := LoadConfig(dir, "p"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", body, err, want)
		}
	}
	write("bridge = br\n", 0o620)
	if _, err := LoadConfig(dir, "p"); err == nil || !strings.Contains(err.Error(), "writable by group") {
		t.Errorf("group-writable: %v", err)
	}
}

func TestListAll(t *testing.T) {
	state, conf := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(state, "profiles", "a", "p"), 0o700)
	os.MkdirAll(filepath.Join(state, "profiles", "b", "p"), 0o700)
	os.MkdirAll(filepath.Join(conf, "profiles"), 0o700)
	os.WriteFile(ConfigPath(conf, "q"), []byte("bridge = br-q\n"), 0o600)
	New(state, conf, "a", nil).Bind("p", "Paris", "Europe/Paris")
	var w strings.Builder
	ListAll(&w, state, conf, []string{"a", "b"})
	lines := strings.Split(strings.TrimSpace(w.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "Paris") || !strings.HasSuffix(lines[0], "a,b") ||
		!strings.Contains(lines[1], "br-q") || !strings.Contains(lines[1], "unbound") {
		t.Errorf("ListAll:\n%s", w.String())
	}
}

func TestSummaries(t *testing.T) {
	state, conf := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(state, "profiles", "a", "p"), 0o700)
	os.MkdirAll(filepath.Join(conf, "profiles"), 0o700)
	os.WriteFile(ConfigPath(conf, "q"), []byte("bridge = br-q\n"), 0o600)
	s := Summaries(state, conf, []string{"a", "b"})
	if len(s) != 2 || s[0].Name != "p" || s[0].Bridge != "-" || !slices.Equal(s[0].Apps, []string{"a"}) ||
		s[1].Name != "q" || s[1].Bridge != "br-q" || s[1].Apps != nil {
		t.Errorf("%+v", s)
	}
}

func TestWriteConfig(t *testing.T) {
	dir := t.TempDir()
	br, sub := "br-w", "10.9.0.0/24"
	in := Config{Bridge: &br, BridgeSubnet: &sub, Allowed: []seal.Allowed{{Match: "1.2.3.4", City: "Paris"}, {Match: "5.6.7.0/24", City: "Rome"}}}
	path, err := WriteConfig(dir, "w", in)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", fi.Mode().Perm())
	}
	out, err := LoadConfig(dir, "w")
	if err != nil || *out.Bridge != br || *out.BridgeSubnet != sub || out.BridgeIPRange != nil || !slices.Equal(out.Allowed, in.Allowed) {
		t.Errorf("%+v %v", out, err)
	}
	if _, err := WriteConfig(dir, "w", in); err == nil {
		t.Error("overwrote an existing config")
	}
}
