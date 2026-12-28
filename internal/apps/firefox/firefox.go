// Package firefox runs Firefox in an ephemeral container, under the seal.
//
// The display is the host's Wayland compositor; the Firefox profile is the sandbox profile's profile/
// entry, mounted at /home/sandbox/profile. One container per profile.
package firefox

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
	fontsDir                            string // --fonts-dir: Windows fonts you own, mounted read-only
	seccompUnconfined, noContentSandbox bool
}

func New() launcher.App { return &App{} }

func (a *App) DefaultImage() string {
	if v := os.Getenv("APP_SANDBOX_FIREFOX_IMAGE"); v != "" {
		return v
	}
	return "app-sandbox-firefox:latest"
}

func (a *App) Profile() []profile.Entry { return []profile.Entry{{Kind: profile.Dir, Rel: "profile"}} }
func (a *App) Exclusive() bool          { return true }

// BuildArgs: 0 builds the image without Microsoft's core fonts (see the Dockerfile).
func (a *App) BuildArgs() []string {
	v := os.Getenv("APP_SANDBOX_MSCOREFONTS")
	if v == "" {
		v = "1"
	}
	return []string{"--build-arg", "MSCOREFONTS=" + v}
}

func (a *App) Help() (string, string) {
	return "Firefox, on the host's Wayland display", fmt.Sprintf(`Runs Firefox in an ephemeral Docker container under the seal: attached to the host bridge, started
only if the exit IP is on the allowlist and geolocates to its city, TZ set from that city.
--no-bridge, --no-ip-check and --net trade that away, as in any other app.

Firefox's content sandbox runs, under apps/firefox/seccomp.json: docker's default seccomp profile
plus unshare, clone and chroot, with AppArmor on and no capabilities. Regenerate it with
apps/firefox/update-seccomp.sh.

The display is the host's Wayland compositor ($WAYLAND_DISPLAY): a client of it can see and
influence other windows to the extent your compositor allows. Arguments that are not flags, and
everything after --, go to firefox.

Environment:
  APP_SANDBOX_FIREFOX_IMAGE (default: %s)
  APP_SANDBOX_MSCOREFONTS (build: 1 downloads Microsoft's core fonts under their EULA, 0 skips)`, a.DefaultImage())
}

func (a *App) Flags(fs *pflag.FlagSet) {
	fs.StringVar(&a.fontsDir, "fonts-dir", "", "mount `DIR` (fonts from a Windows install you own: Segoe UI, Calibri, ...) read-only for fontconfig")
	fs.BoolVar(&a.useGPU, "gpu", false, "pass /dev/dri through")
	fs.BoolVar(&a.useAudio, "audio", false, "pass the host's pulse/pipewire-pulse socket through")
	fs.BoolVar(&a.seccompUnconfined, "seccomp-unconfined", false, "run without docker's seccomp and AppArmor profiles instead of the bundled one")
	fs.BoolVar(&a.noContentSandbox, "no-content-sandbox", false, "switch Firefox's content sandbox off and keep docker's default seccomp profile")
}

// Arg forwards everything that is not a flag to firefox.
func (a *App) Arg(c *launcher.Core, args []string) (int, error) {
	c.AppArgs = append(c.AppArgs, args[0])
	return 1, nil
}

func (a *App) Validate(c *launcher.Core) error {
	if a.seccompUnconfined && a.noContentSandbox {
		return errors.New("firefox: --seccomp-unconfined and --no-content-sandbox are alternatives, pick one")
	}
	return nil
}

// Prepare wires up Wayland, prefs and devices, and builds the firefox command line.
func (a *App) Prepare(c *launcher.Core, r *launcher.Run) error {
	// Prefs are default-branch ones from the image's defaults/pref/, not a user.js in the profile.
	r.Mount(filepath.Join(c.AppDir, "sandbox-prefs.js") + ":/usr/lib/firefox-esr/defaults/pref/zz-sandbox.js:ro")
	r.Tag("fp:fpp")
	if a.fontsDir != "" {
		dir := launcher.ExpandTilde(a.fontsDir)
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return fmt.Errorf("--fonts-dir: %s is not a directory", dir)
		}
		dir, err := launcher.Canonical(dir)
		if err != nil {
			return err
		}
		r.Mount(dir + ":/usr/share/fonts/windows:ro")
		r.Tag("fonts:own")
	}

	// --- display and devices ---
	r.Tag("firefox")
	if err := (launcher.Desktop{Wayland: true, GPU: a.useGPU, Audio: a.useAudio}).Prepare(c, r); err != nil {
		return err
	}
	r.Env("MOZ_ENABLE_WAYLAND=1")

	// --- hardening ---
	// No capabilities, and the home directory is a tmpfs: only the profile outlives the container.
	// Firefox's content sandbox needs user namespaces, which docker's default seccomp profile
	// refuses (unshare, clone with CLONE_NEW* flags, chroot). The bundled profile is that default
	// plus exactly those three; mount, setns, bpf and the rest stay denied and AppArmor stays on.
	// --seccomp-unconfined drops both profiles instead, --no-content-sandbox keeps docker's default
	// and turns the sandbox off.
	owner := fmt.Sprintf("uid=%d,gid=%d", c.HostUID, c.HostGID)
	r.Security = append(r.Security, "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--shm-size", "2g",
		"--tmpfs", home+":rw,mode=0700,"+owner,
		"--tmpfs", "/tmp:rw,mode=1777")
	switch {
	case a.seccompUnconfined:
		r.Security = append(r.Security, "--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined", "--security-opt", "label=disable")
		r.Tag("ff-sandbox:seccomp-unconfined")
	case a.noContentSandbox:
		r.Env("MOZ_DISABLE_CONTENT_SANDBOX=1")
		r.Tag("ff-sandbox:off")
	default:
		prof := filepath.Join(c.AppDir, "seccomp.json")
		if _, err := os.Stat(prof); err != nil {
			return fmt.Errorf("firefox: %s is missing — run apps/firefox/update-seccomp.sh in the repo, then make build", prof)
		}
		r.Security = append(r.Security, "--security-opt", "seccomp="+prof)
		r.Tag("ff-sandbox:seccomp")
	}

	// --- command ---
	r.Cmd = append([]string{"firefox", "--no-remote", "--profile", home + "/profile"}, c.AppArgs...)
	r.Name = c.ProfileName
	r.Workdir = home
	r.Announce = true
	return nil
}
