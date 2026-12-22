// Package pick asks, inline on the terminal, for what the command line left out: today the
// profile, and the network config of a new one. Each question collapses to one answer line.
package pick

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/charmbracelet/huh"

	"claude-sandbox/internal/ids"
	"claude-sandbox/internal/profile"
	"claude-sandbox/internal/seal"
)

// ErrInterrupted is Ctrl-C or Esc at a question.
var ErrInterrupted = errors.New("interrupted")

// Option values that cannot be names (profile ids and interface names start alphanumeric).
const (
	newProfile    = "+new"
	otherBridge   = "+other"
	exitsDiscover = "+discover"
	exitsType     = "+type"
	exitsNone     = "+none"
)

// Asker asks on In and draws on Out, the terminal.
type Asker struct {
	In  io.Reader
	Out io.Writer
	// Discover finds the exits of a sandbox on bridge (with subnet, if one was chosen), calling
	// progress after every check. It is the survey's only network access, run only on request.
	Discover func(bridge, subnet string, progress func(checks int, seen []seal.Exit)) ([]seal.Exit, error)
}

// Profile asks for app's profile among rows, or for a new one: its name, bridge (defBridge, the
// one used without a config, or a discovered or typed one), the bridge's subnet when it has
// several, and its allowed exits. cfg is nil unless something is to be written to confPath(name).
func (a Asker) Profile(app, defBridge string, rows []profile.Summary, confPath func(string) string) (name string, cfg *profile.Config, err error) {
	name = "default"
	if err := askAs(a, huh.NewSelect[string]().
		Title(fmt.Sprintf("Profile for %s", app)).
		Options(profileOptions(rows)...).
		Value(&name), "Profile for "+app, &name, func(v string) string {
		if v == newProfile {
			return "new"
		}
		return v
	}); err != nil {
		return "", nil, err
	}
	if name != newProfile {
		return name, nil, nil
	}

	name = ""
	if err := a.ask(huh.NewInput().Title("New profile name").Validate(validName(rows)).Value(&name), "New profile name", &name); err != nil {
		return "", nil, err
	}
	cfg = &profile.Config{}

	bridges := seal.HostBridges()
	bridge := ""
	if err := askAs(a, huh.NewSelect[string]().
		Title("Bridge").
		Options(bridgeOptions(defBridge, bridges)...).
		Value(&bridge), "Bridge", &bridge, func(v string) string {
		switch v {
		case "":
			return defBridge + " (default)"
		case otherBridge:
			return "other"
		}
		return v
	}); err != nil {
		return "", nil, err
	}
	if bridge == otherBridge {
		bridge = ""
		if err := a.ask(huh.NewInput().Title("Bridge name").Validate(validBridge).Value(&bridge), "Bridge name", &bridge); err != nil {
			return "", nil, err
		}
		if !slices.ContainsFunc(bridges, func(b seal.HostBridge) bool { return b.Name == bridge }) {
			fmt.Fprintf(a.Out, "  (no bridge %s on this host yet; it is checked when the sandbox starts)\n", bridge)
		}
	}
	if bridge != "" {
		cfg.Bridge = &bridge
	}

	if subnets := subnetsOf(orDefault(bridge, defBridge), bridges); len(subnets) > 1 {
		subnet := subnets[0]
		opts := huh.NewOptions(subnets...)
		if err := a.ask(huh.NewSelect[string]().
			Title("Subnet on "+orDefault(bridge, defBridge)).
			Options(opts...).
			Value(&subnet), "Subnet on "+orDefault(bridge, defBridge), &subnet); err != nil {
			return "", nil, err
		}
		cfg.BridgeSubnet = &subnet
	}

	// The exits are discovered only on request: nothing goes on the network unasked.
	onHost := slices.ContainsFunc(bridges, func(b seal.HostBridge) bool { return b.Name == orDefault(bridge, defBridge) })
	how := exitsType
	if err := askAs(a, huh.NewSelect[string]().
		Title("Allowed exits").
		Options(exitOptions(orDefault(bridge, defBridge), onHost && a.Discover != nil)...).
		Value(&how), "Allowed exits", &how, func(v string) string {
		switch v {
		case exitsDiscover:
			return "discover"
		case exitsNone:
			return "none"
		}
		return "type"
	}); err != nil {
		return "", nil, err
	}
	if how == exitsNone {
		return a.finish(name, cfg, confPath)
	}
	allow := ""
	if how == exitsDiscover {
		allow = a.discover(orDefault(bridge, defBridge), deref(cfg.BridgeSubnet))
	}
	if err := askAs(a, huh.NewInput().
		Title("Allowed exits").
		Description("ip=city, comma separated; blank uses the allowed-ips file").
		Validate(func(s string) error { _, err := parseAllowed(s); return err }).
		Value(&allow), "Allowed exits", &allow, func(v string) string { return orDefault(strings.TrimSpace(v), "none") }); err != nil {
		return "", nil, err
	}
	cfg.Allowed, _ = parseAllowed(allow)
	return a.finish(name, cfg, confPath)
}

// finish offers to write cfg, if it holds anything.
func (a Asker) finish(name string, cfg *profile.Config, confPath func(string) string) (string, *profile.Config, error) {
	if cfg.Bridge == nil && cfg.BridgeSubnet == nil && len(cfg.Allowed) == 0 {
		return name, nil, nil
	}
	write := true
	q := "Write " + confPath(name)
	if err := askAs(a, huh.NewConfirm().Title(q+"?").Value(&write), q, &write, func(v bool) string {
		if v {
			return "yes"
		}
		return "no"
	}); err != nil {
		return "", nil, err
	}
	if !write {
		return name, nil, nil
	}
	return name, cfg, nil
}

// discover runs a.Discover with a progress line, and gives what it found as the input's value. A
// failure is a note: the exits can still be typed.
func (a Asker) discover(bridge, subnet string) string {
	fmt.Fprintf(a.Out, "  checking the exit of %s…", bridge)
	exits, err := a.Discover(bridge, subnet, func(n int, seen []seal.Exit) {
		fmt.Fprintf(a.Out, "\r\x1b[K  checking the exit of %s… %s (%d checks)", bridge, describeExits(seen), n)
	})
	fmt.Fprint(a.Out, "\r\x1b[K")
	if err != nil {
		fmt.Fprintf(a.Out, "  (could not discover the exits: %v)\n", err)
		return ""
	}
	fmt.Fprintf(a.Out, "  exits of %s: %s\n", bridge, describeExits(exits))
	var set []string
	for _, e := range exits {
		set = append(set, seal.Allowed{Match: e.IP, City: e.City}.String())
	}
	return strings.Join(set, ",")
}

func describeExits(exits []seal.Exit) string {
	var s []string
	for _, e := range exits {
		s = append(s, e.IP+" "+orDefault(e.City, "unknown city"))
	}
	return strings.Join(s, ", ")
}

// ask runs one question, then leaves its answer as a single line where it was drawn.
func (a Asker) ask(f huh.Field, q string, v *string) error {
	return askAs(a, f, q, v, func(s string) string { return s })
}

func askAs[T any](a Asker, f huh.Field, q string, v *T, show func(T) string) error {
	err := huh.NewForm(huh.NewGroup(f)).
		WithInput(a.In).
		WithOutput(a.Out).
		WithShowHelp(false).
		Run()
	if errors.Is(err, huh.ErrUserAborted) {
		return ErrInterrupted
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "? %s: %s\n", q, show(*v))
	return nil
}

// profileOptions are the rows as aligned columns, with default (new if absent) and, last, a new
// profile.
func profileOptions(rows []profile.Summary) []huh.Option[string] {
	if !slices.ContainsFunc(rows, func(s profile.Summary) bool { return s.Name == "default" }) {
		rows = append([]profile.Summary{{Name: "default", Bridge: "-", City: "new"}}, rows...)
	}
	w := 0
	for _, r := range rows {
		w = max(w, len(r.Name))
	}
	var opts []huh.Option[string]
	for _, r := range rows {
		label := fmt.Sprintf("%-*s  %-16s %-20s %s", w, r.Name, r.Bridge, orDefault(r.City, "unbound"), orDefault(strings.Join(r.Apps, ","), "-"))
		opts = append(opts, huh.NewOption(strings.TrimRight(label, " "), r.Name))
	}
	return append(opts, huh.NewOption("+ new profile…", newProfile))
}

// bridgeOptions are the default bridge (value "", writes no key), the other host bridges, and
// one to type a name.
func bridgeOptions(def string, bridges []seal.HostBridge) []huh.Option[string] {
	w := len(def)
	for _, b := range bridges {
		w = max(w, len(b.Name))
	}
	label := func(name string, addrs []string) string {
		return fmt.Sprintf("%-*s  %s", w, name, orDefault(strings.Join(addrs, ", "), "no IPv4 address"))
	}
	var defAddrs []string
	var opts []huh.Option[string]
	for _, b := range bridges {
		if b.Name == def {
			defAddrs = b.Addrs
			continue
		}
		opts = append(opts, huh.NewOption(label(b.Name, b.Addrs), b.Name))
	}
	d := label(def, defAddrs) + "  (default)"
	if defAddrs == nil {
		d = fmt.Sprintf("%-*s  (default, not on this host)", w, def)
	}
	opts = append([]huh.Option[string]{huh.NewOption(d, "")}, opts...)
	return append(opts, huh.NewOption("Other…", otherBridge))
}

// exitOptions are the ways to give the allowed exits; discovering them needs the bridge on this
// host.
func exitOptions(bridge string, canDiscover bool) []huh.Option[string] {
	opts := []huh.Option[string]{
		huh.NewOption("Type them", exitsType),
		huh.NewOption("None (use the allowed-ips file)", exitsNone),
	}
	if canDiscover {
		opts = append([]huh.Option[string]{huh.NewOption("Discover from "+bridge+" (checks its exit now)", exitsDiscover)}, opts...)
	}
	return opts
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func subnetsOf(name string, bridges []seal.HostBridge) []string {
	for _, b := range bridges {
		if b.Name == name {
			return b.Subnets
		}
	}
	return nil
}

func validName(rows []profile.Summary) func(string) error {
	return func(s string) error {
		if !ids.IsPlausibleID(s) {
			return errors.New("letters, digits, '.', '_' and '-', starting with a letter or digit")
		}
		if slices.ContainsFunc(rows, func(r profile.Summary) bool { return r.Name == s }) {
			return fmt.Errorf("profile %s exists", s)
		}
		return nil
	}
}

func validBridge(s string) error {
	if !seal.ValidBridgeName(s) {
		return errors.New("not an interface name")
	}
	return nil
}

// parseAllowed reads a comma separated list of ip=city; blank is none.
func parseAllowed(s string) ([]seal.Allowed, error) {
	var out []seal.Allowed
	for _, e := range strings.Split(s, ",") {
		if strings.TrimSpace(e) == "" {
			continue
		}
		a, err := seal.ParseAllowed(e)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
