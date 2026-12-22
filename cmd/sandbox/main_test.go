package main

import (
	"slices"
	"testing"
)

func TestParseTop(t *testing.T) {
	for _, c := range []struct {
		args    []string
		profile string
		rest    []string
		err     bool
	}{
		{[]string{"claude-code", "--profile", "x"}, "", []string{"claude-code", "--profile", "x"}, false},
		{[]string{"--profile", "work", "claude-code", "-c"}, "work", []string{"claude-code", "-c"}, false},
		{[]string{"--profile=work", "firefox"}, "work", []string{"firefox"}, false},
		{[]string{"--profile"}, "", nil, true},
		{[]string{"--profile="}, "", nil, true},
	} {
		top, rest, err := parseTop(c.args)
		if (err != nil) != c.err || top.profile != c.profile || (!c.err && !slices.Equal(rest, c.rest)) {
			t.Errorf("%q: got %+v %q %v", c.args, top, rest, err)
		}
	}
	if top, _, _ := parseTop([]string{"--profile", "w", "--list-profiles"}); !top.listProfiles {
		t.Error("--list-profiles after --profile")
	}
}
