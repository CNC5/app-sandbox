package main

import (
	"slices"
	"testing"

	"github.com/spf13/cobra"

	"app-sandbox/internal/launcher"
)

// parsed runs args through the root command, with a runner that parses and stops.
func parsed(t *testing.T, args ...string) (string, *launcher.Core, error) {
	t.Setenv("APP_SANDBOX_PROFILE", "")
	var name string
	var c *launcher.Core
	root := newRoot(func(n string, app launcher.App, o *launcher.Options, cmd *cobra.Command, args []string) error {
		name, c = n, launcher.NewCore(n, "")
		return c.Parse(app, o, flagSet(cmd), args)
	})
	root.SetArgs(args)
	return name, c, root.Execute()
}

func TestSharedFlags(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		app     string
		profile string
		rest    []string
	}{
		{[]string{"--profile", "work", "claude-code", "-c"}, "claude-code", "work", []string{"-c"}},
		{[]string{"claude-code", "--profile", "work", "-c"}, "claude-code", "work", []string{"-c"}},
		{[]string{"--profile=work", "firefox", "--private-window"}, "firefox", "work", []string{"--private-window"}},
		{[]string{"--no-ip-check", "firefox", "--", "--profile", "x"}, "firefox", "default", []string{"--profile", "x"}},
		{[]string{"claude-code", "-p", "x", "--model", "opus"}, "claude-code", "default", []string{"-p", "x", "--model", "opus"}},
		{[]string{"exec", "ls", "--profile", "x"}, "exec", "default", []string{"ls", "--profile", "x"}},
	} {
		name, c, err := parsed(t, tc.args...)
		if err != nil || name != tc.app || c.ProfileName != tc.profile || !slices.Equal(c.AppArgs, tc.rest) {
			t.Errorf("%q: got %s %+v %v", tc.args, name, c, err)
		}
	}
	if _, c, err := parsed(t, "--no-ip-check", "--net", "none", "firefox"); err != nil || c.IPCheck || c.Net != "none" {
		t.Errorf("seal flags before the app: %+v %v", c, err)
	}
	for _, args := range [][]string{{"--profile", "firefox"}, {"firefox", "--profile"}, {"firefox", "--profile="}, {"nosuchapp"}} {
		if _, _, err := parsed(t, args...); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
}

func TestHelp(t *testing.T) {
	if _, _, err := parsed(t, "firefox", "--help"); err != nil {
		t.Errorf("app --help: %v", err)
	}
}
