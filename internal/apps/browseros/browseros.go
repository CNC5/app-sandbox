// Package browseros runs Claude Code and BrowserOS neo, a Chromium fork for AI agents, in one
// ephemeral container, with Claude connected to the browser's MCP server.
//
// It is the claude-code app with a browser added: the same flags, projects, instances, credentials
// and profile, and an image built FROM claude-code's. The browser starts in the background (see
// apps/browseros/with-browseros), its output hidden unless --browser-log; Claude then starts in
// the foreground as it does in claude-code. The display is the host's Wayland compositor; the
// browser's user-data-dir is the profile's .browseros/ entry. One container per profile, since
// Chromium locks its user-data-dir.
package browseros

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"app-sandbox/internal/apps/claudecode"
	"app-sandbox/internal/assets"
	"app-sandbox/internal/launcher"
	"app-sandbox/internal/msg"
	"app-sandbox/internal/profile"
)

// port is the browser's MCP proxy, pinned with --browseros-proxy-port by with-browseros.
const port = 9200

// containerLog is where a --browser-log=FILE from the host is mounted.
const containerLog = "/run/browseros.log"

// projectLog is what --browser-log alone passes, and what its help shows: a log in the project.
const projectLog = "PROJECT/.browseros.log"

type App struct {
	*claudecode.App

	useGPU, useAudio                    bool
	seccompUnconfined, noBrowserSandbox bool
	telemetry                           bool   // --telemetry: leave the vendor's analytics as shipped
	logOn                               bool   // --browser-log
	logFile                             string // --browser-log=FILE, a host path
}

func New() launcher.App { return &App{App: claudecode.NewApp()} }

func (a *App) DefaultImage() string {
	if v := os.Getenv("APP_SANDBOX_BROWSEROS_IMAGE"); v != "" {
		return v
	}
	return "app-sandbox-browseros:latest"
}

// Base is the claude-code image, which this one adds the browser to.
func (a *App) Base() (string, string, []string, error) {
	dir, err := assets.AppDir(launcher.CacheDir(), "claude-code")
	return a.App.DefaultImage(), dir, a.App.BuildArgs(), err
}

// Profile is claude-code's, plus the browser's user-data-dir.
func (a *App) Profile() []profile.Entry {
	return append(a.App.Profile(), profile.Entry{Kind: profile.Dir, Rel: ".browseros"})
}
func (a *App) Exclusive() bool { return true }

// BuildArgs: a sha256 pins the download, which the CDN serves unversioned (see the Dockerfile).
func (a *App) BuildArgs() []string {
	return []string{"--build-arg", "BROWSEROS_SHA256=" + os.Getenv("APP_SANDBOX_BROWSEROS_SHA256")}
}

func (a *App) Help() (string, string) {
	_, claude := a.App.Help()
	return "Claude Code driving BrowserOS neo, a Chromium fork for AI agents, in one container", fmt.Sprintf(`Runs BrowserOS neo and Claude Code in one ephemeral Docker container, with Claude connected to the
browser's MCP server (http://127.0.0.1:%d/mcp, passed with --mcp-config; the profile's config is
not written). The browser opens on the host's Wayland display and runs in the background, its
output hidden unless --browser-log; Claude starts in the foreground, exactly as in claude-code,
and the container ends with it. Everything below the line is claude-code's.

The image is built FROM claude-code's (built first if missing). --build rebuilds only the
browser layer: update Claude and the toolchains with '%s claude-code --build'.

Chromium's user-namespace sandbox runs under apps/browseros/seccomp.json: docker's default
seccomp profile plus unshare, clone and chroot. --containers runs the container unconfined
anyway. Telemetry is off by default: Chromium's through managed policies
(apps/browseros/policies.json), the bundled server's PostHog analytics and Sentry reports through
its environment. --telemetry leaves both as shipped.

Environment:
  APP_SANDBOX_BROWSEROS_IMAGE (default: %s)
  APP_SANDBOX_BROWSEROS_SHA256 (build: the .deb's sha256, printed by every build; checked when set)

────────────────────────────────────────────────────────────────────────────────────────────────

%s`, port, msg.Prog, a.DefaultImage(), strings.ReplaceAll(claude, msg.Prog+" claude-code", msg.Prog+" browseros"))
}

func (a *App) Flags(fs *pflag.FlagSet) {
	a.App.Flags(fs)
	fs.BoolVar(&a.useGPU, "gpu", false, "pass /dev/dri through, for the browser")
	fs.BoolVar(&a.useAudio, "audio", false, "pass the host's pulse/pipewire-pulse socket through, for the browser")
	fs.Var(browserLog{a}, "browser-log", "write the browser's and its server's output to FILE, a host path, instead of hiding it")
	fs.Lookup("browser-log").NoOptDefVal = projectLog
	fs.BoolVar(&a.seccompUnconfined, "seccomp-unconfined", false, "run without docker's seccomp and AppArmor profiles instead of the bundled one")
	fs.BoolVar(&a.noBrowserSandbox, "no-browser-sandbox", false, "switch Chromium's sandbox off (--no-sandbox) and keep docker's default seccomp profile")
	fs.BoolVar(&a.telemetry, "telemetry", false, "leave the vendor's telemetry on, as shipped")
}

// browserLog is --browser-log[=FILE]: alone it logs into the project, with a value to that file.
type browserLog struct{ a *App }

func (b browserLog) String() string { return "" }

// Type is empty so the help shows --browser-log[=PROJECT/.browseros.log] and no value name.
func (b browserLog) Type() string { return "" }

func (b browserLog) Set(v string) error {
	b.a.logOn = true
	if v != projectLog {
		b.a.logFile = v
	}
	return nil
}

func (a *App) Validate(c *launcher.Core) error {
	if err := a.App.Validate(c); err != nil {
		return err
	}
	if a.seccompUnconfined && a.noBrowserSandbox {
		return errors.New("browseros: --seccomp-unconfined and --no-browser-sandbox are alternatives, pick one")
	}
	return nil
}

// Prepare is claude-code's, with the browser started in front of claude and connected to it.
func (a *App) Prepare(c *launcher.Core, r *launcher.Run) error {
	if err := a.App.Prepare(c, r); err != nil {
		return err
	}
	if err := (launcher.Desktop{Wayland: true, GPU: a.useGPU, Audio: a.useAudio}).Prepare(c, r); err != nil {
		return err
	}
	r.Security = append(r.Security, "--shm-size", "2g")
	r.Env("BROWSEROS_PORT=" + strconv.Itoa(port))
	r.Tag("browseros")

	if a.telemetry {
		r.Tag("telemetry:on")
	} else {
		// Managed policies, read-only and outside the profile, so the sandbox cannot turn them off.
		r.Mount(filepath.Join(c.AppDir, "policies.json") + ":/etc/chromium/policies/managed/zz-sandbox.json:ro")
		r.Env("CLAW_ANALYTICS_ENABLED=false")
		r.Env("CLAW_SENTRY_DSN=")
		r.Tag("telemetry:off")
	}

	if a.logOn {
		if a.logFile == "" {
			r.Env("BROWSEROS_LOG=" + r.Workdir + "/.browseros.log")
		} else {
			// Created here, so docker mounts a file and not a directory, and it stays the caller's.
			path, err := filepath.Abs(launcher.ExpandTilde(a.logFile))
			if err != nil {
				return err
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				return fmt.Errorf("--browser-log: %w", err)
			}
			f.Close()
			r.Mount(path + ":" + containerLog)
			r.Env("BROWSEROS_LOG=" + containerLog)
		}
		r.Tag("browser-log")
	}

	// --- the browser's sandbox ---
	// Chromium's user-namespace sandbox needs unshare, clone and chroot, which docker's default
	// seccomp profile refuses; the bundled profile is that default plus exactly those three.
	// --containers already runs the container unconfined, which covers it.
	switch {
	case a.Containers():
		r.Tag("bos-sandbox:unconfined")
	case a.seccompUnconfined:
		r.Security = append(r.Security, "--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined", "--security-opt", "label=disable")
		r.Tag("bos-sandbox:seccomp-unconfined")
	case a.noBrowserSandbox:
		r.Env("BROWSEROS_ARGS=--no-sandbox")
		r.Tag("bos-sandbox:off")
	default:
		prof := filepath.Join(c.AppDir, "seccomp.json")
		if _, err := os.Stat(prof); err != nil {
			return fmt.Errorf("browseros: %s is missing — run apps/browseros/update-seccomp.sh in the repo, then make build", prof)
		}
		r.Security = append(r.Security, "--security-opt", "seccomp="+prof)
		r.Tag("bos-sandbox:seccomp")
	}

	// --- command: the browser first, then claude (or --shell's bash), connected to it ---
	if r.Cmd[0] == "claude" {
		mcp := fmt.Sprintf(`{"mcpServers":{"browseros":{"type":"http","url":"http://127.0.0.1:%d/mcp"}}}`, port)
		r.Cmd = slices.Insert(r.Cmd, 1, "--mcp-config", mcp)
	}
	r.Cmd = append([]string{"with-browseros"}, r.Cmd...)
	return nil
}
