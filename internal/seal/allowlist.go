// Package seal is the app-independent seal: the exit-IP/city allowlist check and the host-bridge
// docker network.
package seal

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Allowed is one allowlist entry: an address or IPv4 CIDR, and the city it must geolocate to.
type Allowed struct {
	Match string
	City  string
}

// ParseAllowed parses one ip=city entry.
func ParseAllowed(ent string) (Allowed, error) {
	bad := fmt.Errorf("allowed IPs: '%s' is not in ip=city form", ent)
	k, v, found := strings.Cut(ent, "=")
	if !found {
		return Allowed{}, bad
	}
	k = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, k)
	v = strings.TrimSpace(v)
	if k == "" || v == "" {
		return Allowed{}, bad
	}
	return Allowed{Match: k, City: v}, nil
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

// LoadAllowed fills the allowlist from list (comma separated ip=city) if it is set, else from file
// (one ip=city per line, # comments). It fails closed: an enabled check with nothing to compare
// against refuses to start.
func LoadAllowed(list, file string) ([]Allowed, error) {
	var out []Allowed
	add := func(e string) error {
		a, err := ParseAllowed(e)
		if err == nil {
			out = append(out, a)
		}
		return err
	}
	if list != "" {
		for _, e := range strings.Split(list, ",") {
			if blank(e) {
				continue
			}
			if err := add(e); err != nil {
				return nil, err
			}
		}
	} else if data, err := os.ReadFile(file); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line, _, _ = strings.Cut(line, "#")
			if blank(line) {
				continue
			}
			if err := add(line); err != nil {
				return nil, err
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("exit-IP check is on but no allowed IPs are configured. Set $CLAUDE_SANDBOX_ALLOWED_IPS or list one ip=city (IP or IPv4 CIDR) per line in %s (or pass --no-ip-check).", file)
	}
	return out, nil
}

var dottedQuad = regexp.MustCompile(`^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$`)

// ip4ToInt parses a dotted-quad IPv4 address; anything else is not one.
func ip4ToInt(s string) (uint32, bool) {
	m := dottedQuad.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	var n uint32
	for _, p := range m[1:] {
		b, _ := strconv.Atoi(p)
		if b > 255 {
			return 0, false
		}
		n = n<<8 | uint32(b)
	}
	return n, true
}

func ip4ToString(n uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", n>>24, n>>16&255, n>>8&255, n&255)
}

func mask(bits int) uint32 {
	if bits <= 0 {
		return 0
	}
	return ^uint32(0) << (32 - bits)
}

// Matches reports whether ip is covered by the allowlist entry (an address or an IPv4 CIDR).
func Matches(ip, entry string) bool {
	netw, bitsStr, isCIDR := strings.Cut(entry, "/")
	if !isCIDR {
		return ip == entry
	}
	bits, err := strconv.Atoi(bitsStr)
	if err != nil || bits < 0 || bits > 32 || strings.ContainsAny(bitsStr, "+-") {
		return false
	}
	ipn, ok1 := ip4ToInt(ip)
	netn, ok2 := ip4ToInt(netw)
	return ok1 && ok2 && ipn&mask(bits) == netn&mask(bits)
}

// String is the entry in ip=city form, as ParseAllowed reads it.
func (a Allowed) String() string { return a.Match + "=" + a.City }
