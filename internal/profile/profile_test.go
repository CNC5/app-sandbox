package profile

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBinding(t *testing.T) {
	s := New(t.TempDir(), "app", nil)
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
	s := New(t.TempDir(), "app", []Entry{{Dir, ".claude", ""}, {File, ".claude.json", "{}"}})
	if got := s.Describe(); got != "~/.claude/ ~/.claude.json" {
		t.Errorf("Describe = %q", got)
	}
	m, err := s.Prepare("default", "/home/claude")
	if err != nil {
		t.Fatal(err)
	}
	d := s.Dir("default")
	want := []string{"-v", d + "/.claude:/home/claude/.claude", "-v", d + "/.claude.json:/home/claude/.claude.json"}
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
	if _, err := s.Prepare("default", "/home/claude"); err == nil {
		t.Error("directory in place of a file entry accepted")
	}
}
