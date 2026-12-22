// Package profile keeps an app's persistent config, by name.
//
// A profile is a name shared by every app. Each app keeps its data in
// $STATE_ROOT/profiles/<app>/<name>/, holding the app's entries, each bind-mounted read-write at the
// same path under the container's home. The name's network settings are in
// $CONFIG_DIR/profiles/<name>.conf (see Config). The name is bound to the exit city of its first
// run, by whichever app; the record lives in $STATE_ROOT/bindings/<name>.city, outside every
// profile, so the sandbox cannot rewrite it. Records from before the name was shared,
// $STATE_ROOT/bindings/<app>/<name>, are still read until a shared one is written.
package profile

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"claude-sandbox/internal/msg"
)

type Kind int

const (
	Dir Kind = iota
	File
)

// Entry is one piece of config: a directory or a file at Rel under the container's home. A file
// is created holding Seed and a newline when missing.
type Entry struct {
	Kind Kind
	Rel  string
	Seed string
}

type Store struct {
	App       string
	Root      string // $STATE_ROOT/profiles/<app>
	BindRoot  string // $STATE_ROOT/bindings
	ConfigDir string // $CONFIG_DIR, holding profiles/<name>.conf
	Entries   []Entry
}

func New(stateRoot, configDir, app string, entries []Entry) *Store {
	return &Store{
		App:       app,
		Root:      filepath.Join(stateRoot, "profiles", app),
		BindRoot:  filepath.Join(stateRoot, "bindings"),
		ConfigDir: configDir,
		Entries:   entries,
	}
}

func (s *Store) Dir(name string) string { return filepath.Join(s.Root, name) }

// bindingFile is the shared record; app names never contain a dot, so it cannot collide with a
// legacy bindings/<app>/ directory.
func bindingFile(bindRoot, name string) string { return filepath.Join(bindRoot, name+".city") }

// Describe gives the entries as container paths, for --help: ~/.claude/ ~/.claude.json
func (s *Store) Describe() string {
	var parts []string
	for _, e := range s.Entries {
		p := "~/" + e.Rel
		if e.Kind == Dir {
			p += "/"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " ")
}

// City is the city a profile is bound to, or "".
func (s *Store) City(name string) string {
	city, _ := s.bound(name)
	return city
}

// bound is the city and whether it came from the shared record rather than this app's legacy one.
func (s *Store) bound(name string) (city string, shared bool) {
	if city := readCity(bindingFile(s.BindRoot, name)); city != "" {
		return city, true
	}
	return readCity(filepath.Join(s.BindRoot, s.App, name)), false
}

func readCity(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	city := ""
	lines := strings.Split(string(data), "\n")
	for _, line := range lines[:len(lines)-1] { // only complete lines, as `read` sees them
		if k, v, _ := strings.Cut(line, "="); k == "city" {
			city = v
		}
	}
	return city
}

// List prints this app's profiles, and the configured names it has no data for yet.
func (s *Store) List(w io.Writer) {
	msg.Info("profiles in %s", s.Root)
	names := dirNames(s.Root)
	for _, n := range confNames(s.ConfigDir) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		fmt.Fprintf(w, "%-20s %-16s %s\n", n, bridgeOf(s.ConfigDir, n), orDefault(s.City(n), "unbound"))
	}
}

// Summary is one profile name, across apps: its bridge column, bound city and the apps holding
// data for it.
type Summary struct {
	Name, Bridge, City string
	Apps               []string
}

// ListAll prints every profile name, across apps: its bridge, bound city and the apps holding data
// for it.
func ListAll(w io.Writer, stateRoot, configDir string, apps []string) {
	msg.Info("profiles in %s and %s", filepath.Join(stateRoot, "profiles"), filepath.Join(configDir, "profiles"))
	for _, s := range Summaries(stateRoot, configDir, apps) {
		fmt.Fprintf(w, "%-20s %-16s %-20s %s\n", s.Name, s.Bridge, orDefault(s.City, "unbound"), orDefault(strings.Join(s.Apps, ","), "-"))
	}
}

// Summaries are every profile name, sorted: those with data for any of apps and those configured.
func Summaries(stateRoot, configDir string, apps []string) []Summary {
	has := map[string][]string{}
	for _, app := range apps {
		for _, n := range dirNames(filepath.Join(stateRoot, "profiles", app)) {
			has[n] = append(has[n], app)
		}
	}
	for _, n := range confNames(configDir) {
		if _, ok := has[n]; !ok {
			has[n] = nil
		}
	}
	names := make([]string, 0, len(has))
	for n := range has {
		names = append(names, n)
	}
	slices.Sort(names)
	bindRoot := filepath.Join(stateRoot, "bindings")
	out := make([]Summary, 0, len(names))
	for _, n := range names {
		city := readCity(bindingFile(bindRoot, n))
		if city == "" {
			// Legacy per-app records: shown only when they agree, else as such.
			var cities []string
			for _, app := range has[n] {
				if c := readCity(filepath.Join(bindRoot, app, n)); c != "" && !slices.Contains(cities, c) {
					cities = append(cities, c)
				}
			}
			city = strings.Join(cities, "|")
		}
		out = append(out, Summary{Name: n, Bridge: bridgeOf(configDir, n), City: city, Apps: has[n]})
	}
	return out
}

func dirNames(root string) []string {
	var out []string
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(root, e.Name())); err != nil || !fi.IsDir() {
			continue
		}
		out = append(out, e.Name())
	}
	return out
}

func confNames(configDir string) []string {
	var out []string
	ents, _ := os.ReadDir(filepath.Join(configDir, "profiles"))
	for _, e := range ents {
		if n, ok := strings.CutSuffix(e.Name(), ".conf"); ok && !strings.HasPrefix(n, ".") && !e.IsDir() {
			out = append(out, n)
		}
	}
	return out
}

// bridgeOf is the bridge column of a listing: the configured bridge, "!" for a config that does
// not load, "-" for none.
func bridgeOf(configDir, name string) string {
	cfg, err := LoadConfig(configDir, name)
	switch {
	case err != nil:
		return "!bad-config"
	case cfg.Bridge != nil:
		return *cfg.Bridge
	}
	return "-"
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// CheckBinding refuses a profile bound to another city than the one we exit from, and says
// whether the profile has to be (re)bound after a successful start. Without an exit city there is
// nothing to compare, so a bound profile is refused too — except offline, where nothing can leak.
func (s *Store) CheckBinding(name, exitCity, network string, rebind bool) (needBind bool, err error) {
	bound, shared := s.bound(name)
	if exitCity == "" {
		if bound != "" && network != "none" {
			return false, fmt.Errorf("profile %s is bound to %s, but no exit city was checked — refusing. Run with the exit-IP check on.", name, bound)
		}
		return false, nil
	}
	same := strings.EqualFold(bound, exitCity)
	if bound != "" && !rebind {
		if !same {
			return false, fmt.Errorf("profile %s is bound to %s, but the exit city is %s — refusing. Use --rebind to bind it to %s.", name, bound, exitCity, exitCity)
		}
		// A legacy record that matches is moved to the shared one.
		return !shared, nil
	}
	return bound == "" || !same || !shared, nil
}

// Prepare creates the profile and its entries and returns the -v flags that mount them under home.
// Bind-mounting a missing source makes docker create a directory, which would break a file entry,
// so every entry exists with its type first.
func (s *Store) Prepare(name, home string) (mounts []string, err error) {
	dir := s.Dir(name)
	if _, err := os.Stat(dir); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		msg.Info("new profile %s for %s in %s", name, s.App, dir)
	}
	for _, e := range s.Entries {
		path := filepath.Join(dir, e.Rel)
		switch e.Kind {
		case Dir:
			os.MkdirAll(path, 0o700) // a failure shows up as the check below
			if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
				return nil, fmt.Errorf("profile entry %s exists but is not a directory", path)
			}
		case File:
			if _, err := os.Stat(path); err != nil {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					return nil, err
				}
				if err := os.WriteFile(path, []byte(e.Seed+"\n"), 0o600); err != nil {
					return nil, err
				}
			}
			if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
				return nil, fmt.Errorf("profile entry %s exists but is not a regular file", path)
			}
		}
		mounts = append(mounts, "-v", path+":"+home+"/"+e.Rel)
	}
	return mounts, nil
}

// Bind records the exit city, for every app. Called last, so a refusal anywhere before the run
// never leaves a profile bound to a city it did not run from.
func (s *Store) Bind(name, city, tz string) error {
	if err := os.MkdirAll(s.BindRoot, 0o700); err != nil {
		return err
	}
	rec := fmt.Sprintf("app=%s\ncity=%s\ntz=%s\n", s.App, city, tz)
	if err := os.WriteFile(bindingFile(s.BindRoot, name), []byte(rec), 0o600); err != nil {
		return err
	}
	msg.Info("profile %s is now bound to %s", name, city)
	return nil
}
