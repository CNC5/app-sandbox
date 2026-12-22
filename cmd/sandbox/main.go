// sandbox — run an app inside an ephemeral, sealed docker container.
//
//	sandbox <app> [options] [app args...]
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

	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Printf("Usage: %s <app> [options] [app args...]\napps: %s\n%s <app> --help for an app's options.\n", msg.Prog, names, msg.Prog)
		if len(args) == 0 {
			return 1
		}
		return 0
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

	err = launcher.Main(launcher.NewCore(name, appDir), app, args[1:])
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
