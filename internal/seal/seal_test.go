package seal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		ip, entry string
		want      bool
	}{
		{"203.0.113.7", "203.0.113.7", true},
		{"203.0.113.7", "203.0.113.8", false},
		{"203.0.113.7", "203.0.113.0/24", true},
		{"203.0.114.7", "203.0.113.0/24", false},
		{"203.0.113.7", "0.0.0.0/0", true},
		{"203.0.113.7", "203.0.113.7/32", true},
		{"203.0.113.7", "203.0.113.0/33", false},
		{"203.0.113.7", "203.0.113.0/+24", false},
		{"203.0.113.7", "203.0.113.0/", false},
		{"2001:db8::1", "2001:db8::/32", false},
		{"2001:db8::1", "2001:db8::1", true},
		{"256.0.0.1", "0.0.0.0/0", false},
	} {
		if got := Matches(c.ip, c.entry); got != c.want {
			t.Errorf("Matches(%q, %q) = %v, want %v", c.ip, c.entry, got, c.want)
		}
	}
}

func TestLoadAllowed(t *testing.T) {
	got, err := LoadAllowed(" 1.2.3.4 = New York , ,10.0.0.0/8=Berlin", "")
	if err != nil || len(got) != 2 || got[0] != (Allowed{"1.2.3.4", "New York"}) || got[1] != (Allowed{"10.0.0.0/8", "Berlin"}) {
		t.Fatalf("env list: %v %v", got, err)
	}
	if _, err := LoadAllowed("1.2.3.4", ""); err == nil || !strings.Contains(err.Error(), "not in ip=city form") {
		t.Errorf("missing = accepted: %v", err)
	}
	if _, err := LoadAllowed("1.2.3.4= ", ""); err == nil {
		t.Errorf("empty city accepted")
	}
	f := filepath.Join(t.TempDir(), "allowed-ips")
	os.WriteFile(f, []byte("# home\n1.2.3.4=Paris # office\n\n   \n5.6.7.8=Rome"), 0o600)
	got, err = LoadAllowed("", f)
	if err != nil || len(got) != 2 || got[0].City != "Paris" || got[1].City != "Rome" {
		t.Fatalf("file: %v %v", got, err)
	}
	if _, err := LoadAllowed("", filepath.Join(t.TempDir(), "none")); err == nil || !strings.Contains(err.Error(), "no allowed IPs are configured") {
		t.Errorf("empty allowlist: %v", err)
	}
}

func TestMatchExit(t *testing.T) {
	allowed := []Allowed{{"203.0.113.0/24", "New York"}}
	ok := `{"status":"success","query":"203.0.113.9","city":"new york","timezone":"America/New_York"}`
	e, _, err := matchExit(ok, "n", allowed)
	if err != nil || e != (Exit{"203.0.113.9", "new york", "America/New_York"}) {
		t.Fatalf("ok reply: %v %v", e, err)
	}
	for body, wantErr := range map[string]string{
		`{"status":"fail","message":"reserved range"}`: "did not report success",
		`not json`:             "did not report success",
		`{"status":"success"}`: "no address",
		`{"status":"success","query":"198.51.100.1","city":"Paris"}`:                         "(Paris) is not in the allowed list",
		`{"status":"success","query":"198.51.100.1"}`:                                        "(unknown city)",
		`{"status":"success","query":"203.0.113.9","city":"Boston"}`:                         "geolocates to 'Boston', expected 'New York'",
		`{"status":"success","query":"203.0.113.9","city":"New York","timezone":"UTC"}`:      "no usable timezone for 'New York' (got 'UTC')",
		`{"status":"success","query":"203.0.113.9","city":"New York","timezone":"../etc/x"}`: "no usable timezone",
	} {
		if _, _, err := matchExit(body, "n", allowed); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("%s: got %v, want %q", body, err, wantErr)
		}
	}
}

func TestPickSubnet(t *testing.T) {
	one := []bridgeAddr{{"10.9.0.0/24", "10.9.0.1"}}
	two := []bridgeAddr{{"10.9.0.0/24", "10.9.0.1"}, {"192.168.5.0/24", "192.168.5.1"}}
	for _, c := range []struct {
		name     string
		b        Bridge
		addrs    []bridgeAddr
		want, gw string
		err      bool
	}{
		{"none", Bridge{}, nil, "", "", false},
		{"one", Bridge{}, one, "10.9.0.0/24", "10.9.0.1", false},
		{"two", Bridge{Name: "br"}, two, "", "", true},
		{"two with range", Bridge{IPRange: "192.168.5.128/25"}, two, "192.168.5.0/24", "192.168.5.1", false},
		{"two with foreign range", Bridge{IPRange: "172.16.0.0/25"}, two, "", "", true},
		{"override", Bridge{Subnet: "192.168.5.0/24"}, two, "192.168.5.0/24", "192.168.5.1", false},
		{"override no match", Bridge{Subnet: "172.16.0.0/16"}, two, "172.16.0.0/16", "", false},
	} {
		want, gw, err := c.b.pickSubnet(c.addrs)
		if want != c.want || gw != c.gw || (err != nil) != c.err {
			t.Errorf("%s: got %q %q %v", c.name, want, gw, err)
		}
	}
}

func TestHostBridges(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"br-b/bridge", "br-a/bridge", "docker0/bridge", "br-0123456789ab/bridge", "eth0"} {
		os.MkdirAll(filepath.Join(dir, p), 0o755)
	}
	old := sysClassNet
	sysClassNet = dir
	defer func() { sysClassNet = old }()
	var names []string
	for _, b := range HostBridges() {
		names = append(names, b.Name)
	}
	if strings.Join(names, " ") != "br-a br-b" {
		t.Errorf("%q", names)
	}
	if !ValidBridgeName("br-x") || ValidBridgeName("-x") || ValidBridgeName("a-very-long-interface") {
		t.Error("ValidBridgeName")
	}
}

func TestDiscoverExits(t *testing.T) {
	seq := func(ips ...string) (func() (Exit, error), *int) {
		n := 0
		return func() (Exit, error) {
			ip := ips[n%len(ips)]
			n++
			return Exit{IP: ip, City: "c-" + ip}, nil
		}, &n
	}
	ips := func(es []Exit) string {
		var s []string
		for _, e := range es {
			s = append(s, e.IP)
		}
		return strings.Join(s, " ")
	}

	p, n := seq("a")
	if got, err := DiscoverExits(p, nil); err != nil || ips(got) != "a" || *n != 2 {
		t.Errorf("same twice: %v %v after %d", got, err, *n)
	}
	p, n = seq("a", "b", "a", "b", "c", "a", "b", "c", "c")
	if got, err := DiscoverExits(p, nil); err != nil || ips(got) != "a b c" || *n != 8 {
		t.Errorf("pool: %v %v after %d", got, err, *n)
	}
	n0 := 0
	rotating := func() (Exit, error) { n0++; return Exit{IP: string(rune('A' + n0))}, nil }
	if got, _ := DiscoverExits(rotating, nil); len(got) != maxChecks || n0 != maxChecks {
		t.Errorf("endless: %d exits after %d", len(got), n0)
	}
	boom := errors.New("boom")
	if _, err := DiscoverExits(func() (Exit, error) { return Exit{}, boom }, nil); !errors.Is(err, boom) {
		t.Errorf("error: %v", err)
	}
	var calls int
	p, _ = seq("a", "b", "a", "b", "a")
	DiscoverExits(p, func(int, []Exit) { calls++ })
	if calls != 5 {
		t.Errorf("progress called %d times", calls)
	}
}
