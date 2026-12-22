package seal

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"claude-sandbox/internal/docker"
	"claude-sandbox/internal/msg"
)

// Exit is where the sandbox network leaves to, as ip-api.com sees it.
type Exit struct {
	IP, City, TZ string
}

type ipAPIReply struct {
	Status   string `json:"status"`
	Query    string `json:"query"`
	City     string `json:"city"`
	Timezone string `json:"timezone"`
}

var tzName = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)+$`)

// matchExit checks an ip-api.com reply against the allowlist. The zone is validated here for form
// only; whether the image has it is the caller's question.
func matchExit(body, network string, allowed []Allowed) (Exit, Allowed, error) {
	r, err := parseReply(body)
	if err != nil {
		return Exit{}, Allowed{}, err
	}
	for _, a := range allowed {
		if !Matches(r.Query, a.Match) {
			continue
		}
		if !strings.EqualFold(r.City, a.City) {
			return Exit{}, a, fmt.Errorf("exit IP %s geolocates to '%s', expected '%s' — refusing to start.", r.Query, orDefault(r.City, "unknown"), a.City)
		}
		// The zone comes from the same reply that just matched the city, and must be a real zone.
		// Anything else is a refusal.
		if !tzName.MatchString(r.Timezone) {
			return Exit{}, a, fmt.Errorf("exit-IP check: no usable timezone for '%s' (got '%s') — refusing to start.", r.City, orDefault(r.Timezone, "none"))
		}
		return Exit{IP: r.Query, City: r.City, TZ: r.Timezone}, a, nil
	}
	return Exit{}, Allowed{}, fmt.Errorf("exit IP %s (%s) is not in the allowed list — refusing to start. Check where network '%s' routes, or the allowlist.", r.Query, orDefault(r.City, "unknown city"), network)
}

// parseReply decodes an ip-api.com reply that reports success and an address.
func parseReply(body string) (ipAPIReply, error) {
	var r ipAPIReply
	if json.Unmarshal([]byte(body), &r) != nil || r.Status != "success" {
		return r, fmt.Errorf("exit-IP check: ip-api.com did not report success: %s", body)
	}
	if r.Query == "" {
		return r, fmt.Errorf("exit-IP check: no address in ip-api.com reply: %s", body)
	}
	return r, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// CheckExitIP asks ip-api.com what address the sandbox network exits from, and where it
// geolocates it. It runs in a throwaway container on the network the sandbox will use, so it sees
// the real path (bridge, egress interface, any VPN on it) and not the host's. The free endpoint is
// HTTP only. Every failure is a refusal; so is a city that differs from the one the allowlist
// expects for that IP. On success the timezone of that city becomes the sandbox's TZ; a missing
// zone, or one the image's tzdata does not have, is a refusal too.
func CheckExitIP(d *docker.Docker, network, image, user string, allowed []Allowed) (Exit, error) {
	body, err := askIPAPI(d, network, image, user)
	if err != nil {
		return Exit{}, err
	}
	exit, entry, err := matchExit(body, network, allowed)
	if err != nil {
		return Exit{}, err
	}
	if d.Command("run", "--rm", "--network", "none", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", user, image, "test", "-f", "/usr/share/zoneinfo/"+exit.TZ).Run() != nil {
		return Exit{}, fmt.Errorf("exit-IP check: timezone '%s' for '%s' is not in the image's tzdata — refusing to start.", exit.TZ, exit.City)
	}
	msg.Info("exit IP %s is allowed (%s), city %s, timezone %s", exit.IP, entry.Match, exit.City, exit.TZ)
	return exit, nil
}

// askIPAPI is ip-api.com's reply, fetched from a throwaway container on network.
func askIPAPI(d *docker.Docker, network, image, user string) (string, error) {
	body, err := d.CombinedOutput("run", "--rm", "--network", network, "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--user", user, image,
		"curl", "-fsS", "--max-time", "10", "http://ip-api.com/json?fields=status,message,query,city,timezone")
	if err != nil {
		return "", fmt.Errorf("exit-IP check: could not reach ip-api.com from network '%s': %s", network, body)
	}
	return body, nil
}

// ProbeExit is network's exit as ip-api.com sees it, checked against nothing.
func ProbeExit(d *docker.Docker, network, image, user string) (Exit, error) {
	body, err := askIPAPI(d, network, image, user)
	if err != nil {
		return Exit{}, err
	}
	r, err := parseReply(body)
	if err != nil {
		return Exit{}, err
	}
	return Exit{IP: r.Query, City: r.City, TZ: r.Timezone}, nil
}

// Discovery limits: a pool is taken as complete after quietChecks checks in a row bring no new
// address, and ip-api.com's free endpoint allows 45 requests a minute.
const (
	quietChecks = 3
	maxChecks   = 20
)

// DiscoverExits finds the exits behind a network: two checks that agree are the one exit;
// otherwise it keeps checking until no new addresses appear. Exits are distinct by IP, in the
// order first seen. progress, if set, is called after every check.
func DiscoverExits(probe func() (Exit, error), progress func(checks int, seen []Exit)) ([]Exit, error) {
	var seen []Exit
	quiet := 0
	for n := 1; n <= maxChecks; n++ {
		e, err := probe()
		if err != nil {
			return seen, err
		}
		if slices.ContainsFunc(seen, func(s Exit) bool { return s.IP == e.IP }) {
			quiet++
		} else {
			seen = append(seen, e)
			quiet = 0
		}
		if progress != nil {
			progress(n, seen)
		}
		if n == 2 && len(seen) == 1 || quiet >= quietChecks {
			break
		}
	}
	return seen, nil
}
