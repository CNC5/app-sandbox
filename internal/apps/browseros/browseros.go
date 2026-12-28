// Package browseros runs BrowserOS neo, a Chromium fork for AI agents, in an ephemeral container,
// under the seal.
//
// The display is the host's Wayland compositor; the browser's user-data-dir is the sandbox
// profile's profile/ entry, mounted at /home/sandbox/profile. One container per profile, since
// Chromium locks its user-data-dir. The browser's own MCP server listens inside the container only.
package browseros

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/pflag"

	"app-sandbox/internal/launcher"
	"app-sandbox/internal/profile"
)

const home = launcher.ContainerHome

type App struct {
	useGPU, useAudio                    bool
	seccompUnconfined, noBrowserSandbox bool
	telemetry                           bool // --telemetry: leave the vendor's analytics as shipped
}

func New() launcher.App { return &App{} }

func (a *App) DefaultImage() string {
	if v := os.Getenv("APP_SANDBOX_BROWSEROS_IMAGE"); v != "" {
		return v
	}
	return "app-sandbox-browseros:latest"
}

func (a *App) Profile() []profile.Entry { return []profile.Entry{{Kind: profile.Dir, Rel: "profile"}} }
func (a *App) Exclusive() bool          { return true }

// BuildArgs: a sha256 pins the download, which the CDN serves unversioned (see the Dockerfile).
func (a *App) BuildArgs() []string {
	return []string{"--build-arg", "BROWSEROS_SHA256=" + os.Getenv("APP_SANDBOX_BROWSEROS_SHA256")}
}

func (a *App) Help() (string, string) {
	return "BrowserOS neo, a Chromium fork for AI agents, on the host's Wayland display", fmt.Sprintf(`Runs BrowserOS neo in an ephemeral Docker container under the seal: attached to the host bridge,
started only if the exit IP is on the allowlist and geolocates to its city, TZ set from that city.
--no-bridge, --no-ip-check and --net trade that away, as in any other app.

Chromium's user-namespace sandbox runs, under apps/browseros/seccomp.json: docker's default seccomp
profile plus unshare, clone and chroot, with AppArmor on and no capabilities. The setuid sandbox
helper is removed from the image; it cannot work without privileges anyway.

Telemetry is switched off by default: Chromium's through managed policies
(apps/browseros/policies.json: metrics, URL-keyed collection, sign-in, sync, WebRTC's local
addresses), and the bundled server's PostHog analytics and Sentry reports through its
environment. --telemetry leaves both as the vendor ships them.

Its MCP server listens inside the container: AI tools on the host or in other sandboxes cannot reach
it. The display is the host's Wayland compositor ($WAYLAND_DISPLAY). Arguments that are not flags,
and everything after --, go to the browser.

Environment:
  APP_SANDBOX_BROWSEROS_IMAGE (default: %s)
  APP_SANDBOX_BROWSEROS_SHA256 (build: the .deb's sha256, printed by every build; checked when set)`, a.DefaultImage())
}

func (a *App) Flags(fs *pflag.FlagSet) {
	fs.BoolVar(&a.useGPU, "gpu", false, "pass /dev/dri through")
	fs.BoolVar(&a.useAudio, "audio", false, "pass the host's pulse/pipewire-pulse socket through")
	fs.BoolVar(&a.seccompUnconfined, "seccomp-unconfined", false, "run without docker's seccomp and AppArmor profiles instead of the bundled one")
	fs.BoolVar(&a.noBrowserSandbox, "no-browser-sandbox", false, "switch Chromium's sandbox off (--no-sandbox) and keep docker's default seccomp profile")
	fs.BoolVar(&a.telemetry, "telemetry", false, "leave the vendor's telemetry on, as shipped")
}

// Arg forwards everything that is not a flag to the browser.
func (a *App) Arg(c *launcher.Core, args []string) (int, error) {
	c.AppArgs = append(c.AppArgs, args[0])
	return 1, nil
}

func (a *App) Validate(c *launcher.Core) error {
	if a.seccompUnconfined && a.noBrowserSandbox {
		return errors.New("browseros: --seccomp-unconfined and --no-browser-sandbox are alternatives, pick one")
	}
	return nil
}

// Prepare wires up Wayland, policies and devices, and builds the browser's command line.
func (a *App) Prepare(c *launcher.Core, r *launcher.Run) error {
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

	// --- display and devices ---
	if err := (launcher.Desktop{Wayland: true, GPU: a.useGPU, Audio: a.useAudio}).Prepare(c, r); err != nil {
		return err
	}

	// --- hardening ---
	// As for firefox: no capabilities, a tmpfs home with only the profile outliving the container,
	// and docker's seccomp profile plus the three syscalls a user-namespace sandbox needs.
	owner := fmt.Sprintf("uid=%d,gid=%d", c.HostUID, c.HostGID)
	r.Security = append(r.Security, "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--shm-size", "2g",
		"--tmpfs", home+":rw,mode=0700,"+owner,
		"--tmpfs", "/tmp:rw,mode=1777")
	var sandboxArgs []string
	switch {
	case a.seccompUnconfined:
		r.Security = append(r.Security, "--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined", "--security-opt", "label=disable")
		r.Tag("bos-sandbox:seccomp-unconfined")
	case a.noBrowserSandbox:
		sandboxArgs = []string{"--no-sandbox"}
		r.Tag("bos-sandbox:off")
	default:
		prof := filepath.Join(c.AppDir, "seccomp.json")
		if _, err := os.Stat(prof); err != nil {
			return fmt.Errorf("browseros: %s is missing — run apps/browseros/update-seccomp.sh in the repo, then make build", prof)
		}
		r.Security = append(r.Security, "--security-opt", "seccomp="+prof)
		r.Tag("bos-sandbox:seccomp")
	}

	// --- command ---
	r.Cmd = append([]string{"browserclaw", "--user-data-dir=" + home + "/profile",
		"--ozone-platform=wayland", "--enable-features=UseOzonePlatform,WaylandWindowDecorations",
		"--lang=en-US", "--no-first-run", "--no-default-browser-check", "--disable-breakpad"}, sandboxArgs...)
	r.Cmd = append(r.Cmd, c.AppArgs...)
	r.Name = c.ProfileName
	r.Workdir = home
	r.Announce = true
	return nil
}
