package launcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
)

// Desktop is what a GUI app gets from the host, each on request: its Wayland compositor, the GPU
// and the pulse (or pipewire-pulse) socket. Sockets land in the container's own runtime dir,
// /run/user/<uid>, which the caller backs with a tmpfs (see RuntimeDir).
type Desktop struct {
	Wayland, GPU, Audio bool
}

// RuntimeDir is the container's XDG_RUNTIME_DIR, at the caller's uid like the host's.
func RuntimeDir(c *Core) string { return "/run/user/" + strconv.Itoa(c.HostUID) }

func hostRuntimeDir(c *Core) string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return RuntimeDir(c)
}

// Prepare mounts what was asked for and sets the env for it.
func (d Desktop) Prepare(c *Core, r *Run) error {
	hostRun, crun := hostRuntimeDir(c), RuntimeDir(c)
	if d.Wayland || d.Audio {
		r.Env("XDG_RUNTIME_DIR=" + crun)
	}
	if d.Wayland {
		wl := os.Getenv("WAYLAND_DISPLAY")
		if wl == "" {
			wl = "wayland-0"
		}
		if !filepath.IsAbs(wl) {
			wl = hostRun + "/" + wl
		}
		if !IsSocket(wl) {
			return fmt.Errorf("no Wayland socket at %s — is $WAYLAND_DISPLAY set?", wl)
		}
		r.Mount(wl + ":" + crun + "/wayland-0")
		r.Env("WAYLAND_DISPLAY=wayland-0")
		r.Tag("display:wayland")
	}

	if d.GPU {
		if fi, err := os.Stat("/dev/dri"); err != nil || !fi.IsDir() {
			return errors.New("--gpu: no /dev/dri on this host")
		}
		r.Security = append(r.Security, "--device", "/dev/dri")
		var gids []int
		ents, _ := filepath.Glob("/dev/dri/*")
		for _, dev := range ents {
			fi, err := os.Stat(dev)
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
	if d.Audio {
		pa := hostRun + "/pulse/native"
		if !IsSocket(pa) {
			return fmt.Errorf("--audio: no pulse socket at %s", pa)
		}
		r.Mount(pa + ":" + crun + "/pulse/native")
		r.Env("PULSE_SERVER=unix:" + crun + "/pulse/native")
		r.Tag("audio")
	}
	return nil
}

// IsSocket reports whether p is a unix socket.
func IsSocket(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}
