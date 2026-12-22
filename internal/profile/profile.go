// Package profile keeps an app's persistent config, by name.
//
// A profile is $STATE_ROOT/profiles/<app>/<name>/ holding the app's entries, each bind-mounted
// read-write at the same path under the container's home. It is bound to the exit city of its
// first run; the record lives in $STATE_ROOT/bindings/<app>/<name>, outside the profile, so the
// sandbox cannot rewrite it.
package profile

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	App      string
	Root     string // $STATE_ROOT/profiles/<app>
	BindRoot string // $STATE_ROOT/bindings/<app>
	Entries  []Entry
}

func New(stateRoot, app string, entries []Entry) *Store {
	return &Store{
		App:      app,
		Root:     filepath.Join(stateRoot, "profiles", app),
		BindRoot: filepath.Join(stateRoot, "bindings", app),
		Entries:  entries,
	}
}

func (s *Store) Dir(name string) string { return filepath.Join(s.Root, name) }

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
	data, err := os.ReadFile(filepath.Join(s.BindRoot, name))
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

func (s *Store) List(w io.Writer) {
	msg.Info("profiles in %s", s.Root)
	ents, _ := os.ReadDir(s.Root)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(s.Root, e.Name())); err != nil || !fi.IsDir() {
			continue
		}
		fmt.Fprintf(w, "%-20s %s\n", e.Name(), orDefault(s.City(e.Name()), "unbound"))
	}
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
	bound := s.City(name)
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
		return false, nil
	}
	return bound == "" || !same, nil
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

// Bind records the exit city. Called last, so a refusal anywhere before the run never leaves a
// profile bound to a city it did not run from.
func (s *Store) Bind(name, city, tz string) error {
	if err := os.MkdirAll(s.BindRoot, 0o700); err != nil {
		return err
	}
	rec := fmt.Sprintf("path=%s\ncity=%s\ntz=%s\n", s.Dir(name), city, tz)
	if err := os.WriteFile(filepath.Join(s.BindRoot, name), []byte(rec), 0o600); err != nil {
		return err
	}
	msg.Info("profile %s is now bound to %s", name, city)
	return nil
}
