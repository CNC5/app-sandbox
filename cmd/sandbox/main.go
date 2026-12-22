// sandbox — run an app inside an ephemeral, sealed docker container.
//
//	sandbox [--profile NAME] <app> [options] [app args...]
//	sandbox --list-profiles
//
// A profile is a name shared by every app: --profile picks it before the app does.
//
// See package launcher for the seal and the app contract, and package apps for the apps.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"claude-sandbox/internal/apps"
	"claude-sandbox/internal/launcher"
	"claude-sandbox/internal/msg"
	"claude-sandbox/internal/profile"
)

var appName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "sandbox: cannot locate the executable: %v\n", err)
		return 1
	}
	// The repo: apps/<name>/ next to the binary holds each app's Dockerfile and files.
	repo := filepath.Dir(self)
	msg.Prog = filepath.Base(self)
	names := strings.Join(apps.Names(), " ")

	top, args, err := parseTop(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %s\n", msg.Prog, err)
		return 1
	}
	if top.listProfiles {
		profile.ListAll(os.Stdout, launcher.StateRoot(), launcher.ConfigDir(), apps.Names())
		return 0
	}
	if len(args) == 0 || top.help {
		fmt.Printf("Usage: %s [--profile NAME] <app> [options] [app args...]\n       %s --list-profiles\napps: %s\n%s <app> --help for an app's options.\n", msg.Prog, msg.Prog, names, msg.Prog)
		fmt.Printf("A profile is shared by every app; its network settings are in %s.\n", profile.ConfigPath(launcher.ConfigDir(), "NAME"))
		if top.help {
			return 0
		}
		return 1
	}
	name := args[0]
	app, ok := apps.Get(name)
	appDir := filepath.Join(repo, "apps", name)
	if !appName.MatchString(name) || !ok {
		fmt.Fprintf(os.Stderr, "%s: no such app: %s (apps: %s)\n", msg.Prog, name, names)
		return 1
	}
	if fi, err := os.Stat(appDir); err != nil || !fi.IsDir() {
		fmt.Fprintf(os.Stderr, "%s: no %s next to the binary — build it inside the repo: go build -o sandbox ./cmd/sandbox\n", msg.Prog, appDir)
		return 1
	}
	msg.Prog += " " + name

	c := launcher.NewCore(name, appDir)
	if top.profile != "" {
		c.SetProfile(top.profile)
	}
	err = launcher.Main(c, app, args[1:])
	var ee launcher.ExitError
	switch {
	case err == nil, errors.Is(err, launcher.ErrDone):
		return 0
	case errors.As(err, &ee):
		return ee.Code
	default:
		fmt.Fprintf(os.Stderr, "%s: %s\n", msg.Prog, err)
		return 1
	}
}

// topOptions are the options before the app's name.
type topOptions struct {
	profile            string
	help, listProfiles bool
}

// parseTop takes the options before the app's name off args.
func parseTop(args []string) (topOptions, []string, error) {
	var t topOptions
	for len(args) > 0 {
		switch args[0] {
		case "-h", "--help":
			t.help = true
			return t, args[1:], nil
		case "--list-profiles":
			t.listProfiles = true
			return t, args[1:], nil
		}
		v, n, ok, err := launcher.TakeValue(args, "--profile")
		if err != nil {
			return t, nil, err
		}
		if !ok {
			break
		}
		if v == "" {
			return t, nil, fmt.Errorf("--profile requires a name")
		}
		t.profile = v
		args = args[n:]
	}
	return t, args, nil
}
