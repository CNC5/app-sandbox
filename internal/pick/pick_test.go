package pick

import (
	"errors"
	"strings"
	"testing"

	"claude-sandbox/internal/profile"
	"claude-sandbox/internal/seal"
)

func TestValidName(t *testing.T) {
	v := validName([]profile.Summary{{Name: "work"}})
	for s, ok := range map[string]bool{"home": true, "a.b-c_1": true, "work": false, "": false, "-x": false, "a/b": false} {
		if (v(s) == nil) != ok {
			t.Errorf("%q: %v", s, v(s))
		}
	}
}

func TestParseAllowed(t *testing.T) {
	a, err := parseAllowed(" 1.2.3.4=Paris , 5.6.7.0/24 = Rome,")
	if err != nil || len(a) != 2 || a[1].City != "Rome" {
		t.Errorf("%v %v", a, err)
	}
	if a, err := parseAllowed("  "); err != nil || a != nil {
		t.Errorf("blank: %v %v", a, err)
	}
	if _, err := parseAllowed("1.2.3.4"); err == nil {
		t.Error("accepted an entry without a city")
	}
}

func TestProfileOptions(t *testing.T) {
	opts := profileOptions([]profile.Summary{{Name: "work", Bridge: "br-w", Apps: []string{"firefox"}}})
	if len(opts) != 3 || opts[0].Value != "default" || opts[1].Value != "work" || opts[2].Value != newProfile ||
		!strings.Contains(opts[1].Key, "unbound") {
		t.Errorf("%+v", opts)
	}
	if opts := profileOptions([]profile.Summary{{Name: "default"}}); len(opts) != 2 {
		t.Errorf("default twice: %+v", opts)
	}
}

func TestBridgeOptions(t *testing.T) {
	opts := bridgeOptions("br-sandbox", []seal.HostBridge{
		{Name: "br-lab", Subnets: []string{"10.9.0.0/24"}, Addrs: []string{"10.9.0.1"}},
		{Name: "br-sandbox", Subnets: []string{"10.20.0.0/24"}, Addrs: []string{"10.20.0.1"}},
	})
	if len(opts) != 3 || opts[0].Value != "" || !strings.Contains(opts[0].Key, "10.20.0.1") ||
		opts[1].Value != "br-lab" || opts[2].Value != otherBridge {
		t.Errorf("%+v", opts)
	}
	if opts := bridgeOptions("br-sandbox", nil); !strings.Contains(opts[0].Key, "not on this host") {
		t.Errorf("%+v", opts)
	}
}

func TestExitOptions(t *testing.T) {
	if o := exitOptions("br-w", true); len(o) != 3 || o[0].Value != exitsDiscover || !strings.Contains(o[0].Key, "br-w") {
		t.Errorf("%+v", o)
	}
	if o := exitOptions("br-w", false); len(o) != 2 || o[0].Value != exitsType || o[1].Value != exitsNone {
		t.Errorf("%+v", o)
	}
}

func TestDiscover(t *testing.T) {
	var out strings.Builder
	a := Asker{Out: &out, Discover: func(bridge, subnet string, progress func(int, []seal.Exit)) ([]seal.Exit, error) {
		if bridge != "br-w" || subnet != "10.9.0.0/24" {
			t.Errorf("%q %q", bridge, subnet)
		}
		seen := []seal.Exit{{IP: "1.2.3.4", City: "Paris"}, {IP: "5.6.7.8", City: "Rome"}}
		progress(1, seen[:1])
		return seen, nil
	}}
	if got := a.discover("br-w", "10.9.0.0/24"); got != "1.2.3.4=Paris,5.6.7.8=Rome" {
		t.Errorf("%q", got)
	}
	if _, err := parseAllowed(a.discover("br-w", "10.9.0.0/24")); err != nil {
		t.Errorf("suggestion does not validate: %v", err)
	}
	a.Discover = func(string, string, func(int, []seal.Exit)) ([]seal.Exit, error) {
		return nil, errors.New("docker not found")
	}
	if got := a.discover("br-w", "10.9.0.0/24"); got != "" || !strings.Contains(out.String(), "could not discover the exits: docker not found") {
		t.Errorf("%q\n%s", got, out.String())
	}
}
