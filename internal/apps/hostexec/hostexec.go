// Package hostexec is the exec app: any host program, run in an ephemeral container under the seal.
//
// The image is only what the seal and the container user need. The host's own /usr and /opt are
// mounted over it read-only at the same paths, with a handful of /etc files, so the program runs
// against the host's libraries, interpreters and data — a script's shebang included. That needs a
// merged-usr host: /bin, /sbin, /lib and /lib64 are the image's symlinks into /usr, and on a host
// where they are real directories they would have nowhere to go (see systemMounts).
//
// Home is a tmpfs; the profile keeps ~/.config, ~/.local/share and ~/.local/state.
package hostexec

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"app-sandbox/internal/ids"
	"app-sandbox/internal/launcher"
	"app-sandbox/internal/msg"
	"app-sandbox/internal/profile"
)

const home = launcher.ContainerHome

// initPath is tini in the image, outside every host mount; docker's own init cannot be used (see
// launcher.Run.NoInit).
const initPath = "/sandbox/bin/tini"

// hostTrees are mounted read-only at the same paths.
var hostTrees = []string{"/usr", "/opt"}

// usrLinks must be symlinks into /usr on the host, as they are in the image. lib32 and libx32
// exist on some hosts only and the image has neither, so they are mounted from /usr when present.
var (
	usrLinks     = []string{"/bin", "/sbin", "/lib", "/lib64"}
	optionalLibs = []string{"/lib32", "/libx32"}
)

// hostEtc are the /etc entries the program may need from the host: the loader cache for the host's
// libraries, certificates, fonts and desktop config. Everything else in /etc is the image's,
// passwd and group included, so the container user resolves.
var hostEtc = []string{
	"ld.so.cache", "ssl", "ca-certificates", "pki", "fonts", "xdg", "gtk-3.0",
	"mime.types", "protocols", "services", "terminfo", "alternatives", "localtime",
}

// reserved are container paths --ro may not cover.
var reserved = []string{home, launcher.ProjectRoot, "/sandbox", "/proc", "/sys", "/dev"}

type App struct {
	workdirName string
	extraMounts []string // -m DIR[:NAME]
	ro          []string // --ro PATH
	noPWD       bool
	desktop     launcher.Desktop

	root string // the host's filesystem root, for tests; "" is /
}

func New() launcher.App { return &App{} }

func (a *App) DefaultImage() string {
	if v := os.Getenv("APP_SANDBOX_EXEC_IMAGE"); v != "" {
		return v
	}
	return "app-sandbox-exec:latest"
}

func (a *App) Profile() []profile.Entry {
	return []profile.Entry{{Kind: profile.Dir, Rel: ".config"}, {Kind: profile.Dir, Rel: ".local/share"}, {Kind: profile.Dir, Rel: ".local/state"}}
}
func (a *App) Exclusive() bool     { return false }
func (a *App) BuildArgs() []string { return nil }

func (a *App) Usage(w io.Writer, c *launcher.Core) {
	fmt.Fprintf(w, `Usage: %s [sandbox options] [--] PROGRAM [args...]

Runs a host program in an ephemeral Docker container under the seal: attached to the host bridge,
started only if the exit IP is on the allowlist and geolocates to its city, TZ set from that city.
PROGRAM is looked up on your $PATH. The first argument that is not an option is the program, and
everything after it is its own.

The host's /usr and /opt are mounted read-only at the same paths, with a few /etc entries:
  %s
so the program runs against the host's libraries. That needs a merged-usr host. Your home is not
mounted: ~ is a tmpfs, with ~/.config, ~/.local/share and ~/.local/state kept in the profile.
$PWD is mounted at /projects/NAME and is the working directory. No capabilities, no setuid.

Sandbox options:
  -m, --mount DIR[:NAME]  Also mount DIR at /projects/NAME. Repeatable.
  -w, --workdir NAME      Name for the $PWD mount (default: basename of $PWD).
      --no-pwd            Do not mount $PWD; start in ~.
      --ro PATH           Mount PATH read-only at the same path: a venv, a toolchain under ~, the
                          rest of what a program outside /usr and /opt needs. Repeatable.
      --wayland           Pass the host's Wayland socket ($WAYLAND_DISPLAY) through.
      --gpu               Pass /dev/dri through.
      --audio             Pass the host's pulse/pipewire-pulse socket through.
%s
Environment:
  APP_SANDBOX_EXEC_IMAGE (default: %s)
%s`, msg.Prog, strings.Join(hostEtc, " "), c.CoreOptions(), c.Image, c.CoreEnv())
}

// ParseArg takes the app's options up to the program; the program and everything after it go to
// c.AppArgs untouched.
func (a *App) ParseArg(c *launcher.Core, args []string) (int, error) {
	for _, o := range []struct {
		names []string
		set   func(string)
	}{
		{[]string{"-m", "--mount"}, func(v string) { a.extraMounts = append(a.extraMounts, v) }},
		{[]string{"-w", "--workdir"}, func(v string) { a.workdirName = v }},
		{[]string{"--ro"}, func(v string) { a.ro = append(a.ro, v) }},
	} {
		if v, n, ok, err := launcher.TakeValue(args, o.names...); ok {
			if err == nil {
				o.set(v)
			}
			return n, err
		}
	}
	switch args[0] {
	case "--no-pwd":
		a.noPWD = true
	case "--wayland":
		a.desktop.Wayland = true
	case "--gpu":
		a.desktop.GPU = true
	case "--audio":
		a.desktop.Audio = true
	default:
		if strings.HasPrefix(args[0], "-") {
			return 0, fmt.Errorf("unknown option %s (put the program after --)", args[0])
		}
		c.AppArgs = append(c.AppArgs, args...)
		return len(args), nil
	}
	return 1, nil
}

func (a *App) Validate(c *launcher.Core) error {
	if len(c.AppArgs) == 0 {
		return fmt.Errorf("no program given: %s [options] [--] PROGRAM [args...]", msg.Prog)
	}
	if a.noPWD && a.workdirName != "" {
		return errors.New("-w/--workdir names the $PWD mount, which --no-pwd leaves out")
	}
	// Before docker is touched: a split-usr host or a typo fails instantly.
	if _, err := a.systemMounts(); err != nil {
		return err
	}
	_, err := exec.LookPath(c.AppArgs[0])
	return err
}

// Prepare mounts the host's system trees, the program and the projects, and sets the command.
func (a *App) Prepare(c *launcher.Core, r *launcher.Run) error {
	mounts, err := a.systemMounts()
	if err != nil {
		return err
	}
	for _, m := range mounts {
		r.Mount(m)
	}

	ro, err := roMounts(a.ro)
	if err != nil {
		return err
	}
	for _, m := range ro {
		r.Mount(m + ":" + m + ":ro")
	}

	var projectSrc, projectName string
	if !a.noPWD {
		if projectSrc, err = launcher.WorkingDir(); err != nil {
			return err
		}
	}
	if projectName, _, err = launcher.MountProjects(r, projectSrc, a.workdirName, a.extraMounts); err != nil {
		return err
	}
	r.Workdir = home
	if projectSrc != "" {
		r.Workdir = launcher.ProjectRoot + "/" + projectName
	}

	prog, mount, err := resolveProg(c.AppArgs[0], projectSrc, r.Workdir, ro)
	if err != nil {
		return err
	}
	if mount != "" {
		msg.Warn("%s is outside /usr and /opt: mounting it alone; what it needs from there takes --ro", prog)
		r.Mount(mount)
	}

	r.Env("PATH=" + containerPath(os.Getenv("PATH"), ro))
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k == "LANG" || strings.HasPrefix(k, "LC_") {
			r.Env(kv)
		}
	}

	if err := a.desktop.Prepare(c, r); err != nil {
		return err
	}

	// No capabilities, and no-new-privileges takes the setuid bit off the host's sudo and friends.
	owner := fmt.Sprintf("uid=%d,gid=%d", c.HostUID, c.HostGID)
	r.Security = append(r.Security, "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--tmpfs", home+":rw,mode=0700,"+owner,
		"--tmpfs", "/tmp:rw,mode=1777",
		"--tmpfs", launcher.RuntimeDir(c)+":rw,mode=0700,"+owner)

	name := filepath.Base(prog)
	r.Tag("exec:"+ids.Sanitize(name), "host-root:ro")
	r.NoInit = true
	r.Cmd = append([]string{initPath, "--", prog}, c.AppArgs[1:]...)
	r.Name = ids.Sanitize(name)
	r.Announce = true
	return nil
}

// systemMounts are the -v specs for the host's trees and /etc entries, or an error on a host that
// is not merged-usr.
func (a *App) systemMounts() ([]string, error) {
	var mounts []string
	for _, t := range hostTrees {
		if isDir(a.root + t) {
			mounts = append(mounts, a.root+t+":"+t+":ro")
		}
	}
	for _, l := range usrLinks {
		if err := a.checkUsrLink(l); err != nil {
			return nil, err
		}
	}
	for _, l := range optionalLibs {
		if _, err := os.Lstat(a.root + l); err != nil {
			continue
		}
		if err := a.checkUsrLink(l); err != nil {
			return nil, err
		}
		mounts = append(mounts, a.root+"/usr"+l+":"+l+":ro")
	}
	for _, e := range hostEtc {
		p := a.root + "/etc/" + e
		if _, err := os.Stat(p); err == nil {
			mounts = append(mounts, p+":/etc/"+e+":ro")
		}
	}
	return mounts, nil
}

// checkUsrLink refuses a split-usr host: l must be a symlink to usr/<l>, as in the image. A real
// directory mounted at l would land on the image's symlink, inside the host's /usr, and hide it.
func (a *App) checkUsrLink(l string) error {
	fi, err := os.Lstat(a.root + l)
	if err != nil {
		return nil // absent is fine: nothing on the host lives there
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		got, err1 := filepath.EvalSymlinks(a.root + l)
		want, err2 := filepath.EvalSymlinks(a.root + "/usr" + l)
		if err1 == nil && err2 == nil && got == want {
			return nil
		}
	}
	return fmt.Errorf("exec needs a merged-usr host, where %s is a symlink to usr%s; on this one it is not", l, l)
}

// resolveProg finds name on the host's PATH and returns the path to run it by in the container,
// and a -v spec when the program is outside every mount. The path is not symlink-resolved: a
// multi-call binary or a wrapper goes by its argv[0], and every mounted tree has the host's layout.
func resolveProg(name, projectSrc, workdir string, ro []string) (prog, mount string, err error) {
	p, err := exec.LookPath(name)
	if err != nil {
		return "", "", err
	}
	if p, err = filepath.Abs(p); err != nil {
		return "", "", err
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", "", err
	}
	if projectSrc != "" {
		for _, q := range []string{p, real} {
			if rel, ok := under(q, projectSrc); ok {
				return filepath.Join(workdir, rel), "", nil
			}
		}
	}
	if inMounted(real, ro) {
		return p, "", nil
	}
	if inReserved(p) {
		return "", "", fmt.Errorf("%s is outside every mount and its path is taken in the container; copy it elsewhere", p)
	}
	return p, real + ":" + p + ":ro", nil
}

// roMounts canonicalises the --ro paths, refusing what is missing or would cover the
// container's own paths.
func roMounts(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		c, err := launcher.Canonical(launcher.ExpandTilde(p))
		if err != nil {
			return nil, fmt.Errorf("--ro %s: %w", p, err)
		}
		if c == "/" || inReserved(c) {
			return nil, fmt.Errorf("--ro %s: %s is the container's own", p, c)
		}
		if inMounted(c, nil) {
			msg.Info("--ro %s: already mounted with the host's system trees", p)
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// containerPath is the host's PATH, minus what the container does not have.
func containerPath(hostPath string, ro []string) string {
	var keep []string
	for _, d := range filepath.SplitList(hostPath) {
		real, err := filepath.EvalSymlinks(d)
		if err != nil || !filepath.IsAbs(d) || !inMounted(real, ro) {
			continue
		}
		keep = append(keep, d)
	}
	if len(keep) == 0 {
		return "/usr/local/bin:/usr/bin:/bin"
	}
	return strings.Join(keep, ":")
}

// inMounted reports whether p (symlink-resolved) is in a host tree or an --ro mount.
func inMounted(p string, ro []string) bool {
	for _, t := range append(append([]string{}, hostTrees...), ro...) {
		if _, ok := under(p, t); ok {
			return true
		}
	}
	return false
}

func inReserved(p string) bool {
	for _, r := range reserved {
		if _, ok := under(p, r); ok {
			return true
		}
	}
	return false
}

// under reports whether p is dir or inside it, and p's path relative to dir.
func under(p, dir string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
