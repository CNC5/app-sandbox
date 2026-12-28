// Package apps is the registry of apps. Adding one means an implementation of launcher.App, an
// entry here, and a directory apps/<name>/ in the repo holding its Dockerfile (embedded by make build).
package apps

import (
	"slices"

	"app-sandbox/internal/apps/browseros"
	"app-sandbox/internal/apps/claudecode"
	"app-sandbox/internal/apps/firefox"
	"app-sandbox/internal/apps/hostexec"
	"app-sandbox/internal/launcher"
)

var registry = map[string]func() launcher.App{
	"browseros":   browseros.New,
	"claude-code": claudecode.New,
	"exec":        hostexec.New,
	"firefox":     firefox.New,
}

func Get(name string) (launcher.App, bool) {
	f, ok := registry[name]
	if !ok {
		return nil, false
	}
	return f(), true
}

func Names() []string {
	var n []string
	for k := range registry {
		n = append(n, k)
	}
	slices.Sort(n)
	return n
}
