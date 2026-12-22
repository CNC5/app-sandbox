// Package firefox runs Firefox in an ephemeral container, under the seal.
//
// The seal is mandatory here (see Validate): there is no --no-ip-check, --no-bridge or --net. The
// display is the host's Wayland compositor; the Firefox profile is the sandbox profile's profile/
// entry, mounted at /home/claude/profile. One container per profile.
package firefox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"

	"claude-sandbox/internal/launcher"
	"claude-sandbox/internal/msg"
	"claude-sandbox/internal/profile"
)

const home = launcher.ContainerHome

type App struct {
	useGPU, useAudio                    bool
	fontsDir                            string // --fonts-dir: Windows fonts you own, mounted read-only
	seccompUnconfined, noContentSandbox bool
}

func New() launcher.App { return &App{} }

func (a *App) DefaultImage() string {
	if v := os.Getenv("CLAUDE_SANDBOX_FIREFOX_IMAGE"); v != "" {
		return v
	}
	return "claude-sandbox-firefox:latest"
}

func (a *App) Profile() []profile.Entry { return []profile.Entry{{Kind: profile.Dir, Rel: "profile"}} }
func (a *App) Exclusive() bool          { return true }

// BuildArgs: 0 builds the image without Microsoft's core fonts (see the Dockerfile).
func (a *App) BuildArgs() []string {
	v := os.Getenv("CLAUDE_SANDBOX_MSCOREFONTS")
	if v == "" {
		v = "1"
	}
	return []string{"--build-arg", "MSCOREFONTS=" + v}
}

func (a *App) Usage(w io.Writer, c *launcher.Core) {
	fmt.Fprintf(w, `Usage: %s [sandbox options] [firefox args...]

Runs Firefox in an ephemeral Docker container under the seal: attached to the host bridge, started
only if the exit IP is on the allowlist and geolocates to its city, TZ set from that city. The seal
cannot be switched off for this app.

Sandbox options:
      --fonts-dir DIR     Mount DIR (fonts from a Windows install you own: Segoe UI, Calibri, ...)
                          read-only for fontconfig. Pages see the fonts that are installed, so
                          this is what makes the font set look like Windows' beyond the core fonts.
      --gpu               Pass /dev/dri through.
      --audio             Pass the host's pulse/pipewire-pulse socket through.
      --seccomp-unconfined
                          Run without docker's seccomp and AppArmor profiles instead of the
                          bundled one, for a host where that profile is not enough.
      --no-content-sandbox
                          Switch Firefox's content sandbox off and keep docker's default seccomp
                          profile. The container is then the only boundary around a renderer.
%s
Firefox's content sandbox runs, under apps/firefox/seccomp.json: docker's default seccomp profile
plus unshare, clone and chroot, with AppArmor on and no capabilities. Regenerate it with
apps/firefox/update-seccomp.sh.

The display is the host's Wayland compositor ($WAYLAND_DISPLAY): a client of it can see and
influence other windows to the extent your compositor allows. Everything after -- goes to firefox.

Environment:
  CLAUDE_SANDBOX_FIREFOX_IMAGE (default: %s)
  CLAUDE_SANDBOX_MSCOREFONTS (build: 1 downloads Microsoft's core fonts under their EULA, 0 skips)
%s`, msg.Prog, c.CoreOptions(), c.Image, c.CoreEnv())
}

func (a *App) ParseArg(c *launcher.Core, args []string) (int, error) {
	if v, n, ok, err := launcher.TakeValue(args, "--fonts-dir"); ok {
		a.fontsDir = v
		return n, err
	}
	switch args[0] {
	case "--gpu":
		a.useGPU = true
	case "--audio":
		a.useAudio = true
	case "--seccomp-unconfined":
		a.seccompUnconfined = true
	case "--no-content-sandbox":
		a.noContentSandbox = true
	default:
		c.AppArgs = append(c.AppArgs, args[0])
	}
	return 1, nil
}

// Validate: the seal is not optional.
func (a *App) Validate(c *launcher.Core) error {
	if !c.IPCheck {
		return errors.New("firefox: --no-ip-check is not available, the seal is the point of this app")
	}
	if !c.BridgeAttached {
		return errors.New("firefox: it runs on the host bridge only; --no-bridge and --net are not available")
	}
	for _, d := range c.DockerExtra {
		if launcher.IsNetworkArg(d) {
			return fmt.Errorf("firefox: --docker-arg %s would replace the sealed network", d)
		}
	}
	if a.seccompUnconfined && a.noContentSandbox {
		return errors.New("firefox: --seccomp-unconfined and --no-content-sandbox are alternatives, pick one")
	}
	return nil
}

func isSocket(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode()&os.ModeSocket != 0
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

	// --- display ---
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = "/run/user/" + strconv.Itoa(c.HostUID)
	}
	wl := os.Getenv("WAYLAND_DISPLAY")
	if wl == "" {
		wl = "wayland-0"
	}
	if !filepath.IsAbs(wl) {
		wl = runtimeDir + "/" + wl
	}
	if !isSocket(wl) {
		return fmt.Errorf("firefox: no Wayland socket at %s — is $WAYLAND_DISPLAY set?", wl)
	}
	crun := "/run/user/" + strconv.Itoa(c.HostUID)
	r.Mount(wl + ":" + crun + "/wayland-0")
	r.Env("XDG_RUNTIME_DIR=" + crun)
	r.Env("WAYLAND_DISPLAY=wayland-0")
	r.Env("MOZ_ENABLE_WAYLAND=1")
	r.Tag("firefox", "display:wayland")

	// --- devices ---
	if a.useGPU {
		if fi, err := os.Stat("/dev/dri"); err != nil || !fi.IsDir() {
			return errors.New("--gpu: no /dev/dri on this host")
		}
		r.Security = append(r.Security, "--device", "/dev/dri")
		var gids []int
		ents, _ := filepath.Glob("/dev/dri/*")
		for _, d := range ents {
			fi, err := os.Stat(d)
			if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
				continue
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); ok && !slices.Contains(gids, int(st.Gid)) {
				gids = append(gids, int(st.Gid))
			}
		}
		slices.Sort(gids)
		for _, g := range gids {
			r.Security = append(r.Security, "--group-add", strconv.Itoa(g))
		}
		r.Tag("gpu")
	}
	if a.useAudio {
		pa := runtimeDir + "/pulse/native"
		if !isSocket(pa) {
			return fmt.Errorf("--audio: no pulse socket at %s", pa)
		}
		r.Mount(pa + ":" + crun + "/pulse/native")
		r.Env("PULSE_SERVER=unix:" + crun + "/pulse/native")
		r.Tag("audio")
	}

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
		"--tmpfs", "/tmp:rw,mode=1777",
		"--tmpfs", crun+":rw,mode=0700,"+owner)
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
