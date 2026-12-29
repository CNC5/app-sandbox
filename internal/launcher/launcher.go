// Package launcher runs an app inside an ephemeral, sealed docker container.
//
// The seal is app-independent and lives here and in package seal: the container is attached to
// the host bridge (no masquerading), the launcher refuses to start unless the network's exit IP is
// on the ip=city allowlist and geolocates to the expected city, TZ is set from that city, and the
// baseline hardening (--pids-limit, plus whatever the app adds) is applied.
//
// An app is an implementation of App, registered in package apps, plus a directory apps/<name>/
// in the repo holding its Dockerfile (the build context of --build) and any files it mounts.
package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/spf13/pflag"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/profile"
)

const (
	ContainerHome = "/home/sandbox"
	ProjectRoot   = "/projects"
)

// App is what an app provides. Help and Flags are called when its command is built; Profile,
// Exclusive, BuildArgs and DefaultImage right after construction; Arg at every argument that is not
// a flag; Validate after parsing, before docker is touched; Prepare after the image exists, the
// seal checks passed and the profile is mounted.
type App interface {
	// DefaultImage is the image used unless --image says otherwise.
	DefaultImage() string
	// Profile lists the config entries a profile holds.
	Profile() []profile.Entry
	// Exclusive allows one container per profile.
	Exclusive() bool
	// BuildArgs are extra `docker build` arguments.
	BuildArgs() []string
	// Help is the one-line summary and the prose of its --help; the flags are listed from Flags,
	// and the shared environment (CoreEnv) is appended.
	Help() (short, long string)
	// Flags defines the app's own flags on fs.
	Flags(fs *pflag.FlagSet)
	// Arg is called with the remaining arguments at each one that is not a flag, and returns how
	// many it consumed (>= 1). What it does not use goes to c.AppArgs.
	Arg(c *Core, args []string) (int, error)
	// Validate may return ErrDone to end the run successfully (e.g. after listing something).
	Validate(c *Core) error
	// Prepare fills r: mounts, env, security flags, tags, the command, its name and workdir.
	Prepare(c *Core, r *Run) error
}

// Based is an app whose image is built FROM another app's. Base names that image, the directory it
// is built from and its build arguments: it is built first when missing, and passed as the BASE
// build argument. --build rebuilds only the app's own image.
type Based interface {
	Base() (image, appDir string, buildArgs []string, err error)
}

// ErrDone ends a run early with exit status 0.
var ErrDone = errors.New("done")

// ExitError ends a run with the given status and no message of its own.
type ExitError struct{ Code int }

func (e ExitError) Error() string { return "exit status " + itoa(e.Code) }

// Core is the launcher's state, which apps read and, through AppArgs, add to.
type Core struct {
	App       string // the app's name
	AppDir    string // apps/<name>, unpacked from the binary
	StateRoot string // $XDG_DATA_HOME/app-sandbox

	Image             string
	Net               string
	Bridge            string
	BridgeSubnet      string
	BridgeIPRange     string
	BridgeGatewayMode string
	AllowedIPs        string
	AllowedIPsFile    string

	BridgeAttached bool
	IPCheck        bool
	ExitIP         string
	ExitCity       string
	ExitTZ         string // timezone of the exit city, becomes TZ in the sandbox

	ProfileName   string
	ProfileDir    string
	Profiles      *profile.Store
	ProfileConfig profile.Config // the name's network settings, below flags and env
	AllApps       []string       // every app's name, for the profile picker

	HostUID, HostGID int
	DockerExtra      []string
	AppArgs          []string // what the app did not recognise, for it to forward
	Docker           *docker.Docker

	doBuild, runAfterBuild, useBridge, rebind, listProfiles, built bool
	envFlags                                                       []string // the user's -e flags

	// Which settings a flag or the environment gave; the profile config fills only the others.
	profileGiven, bridgeSet, subnetSet, ipRangeSet, gwModeSet, allowedSet bool
}

// Run is what an app's Prepare fills in for the final `docker run`.
type Run struct {
	Mounts   []string // -v ... flags
	AutoEnv  []string // launcher-derived -e flags; emitted before the user's
	Security []string
	Tags     []string // APP_SANDBOX_FLAGS, for the status line
	Cmd      []string
	Name     string // container name: sandbox-<app>-<Name>-<pid>
	Workdir  string
	Announce bool // print the final tags (for apps with no status line)
	// NoInit drops docker's --init, for an app that brings its own: docker mounts its init at
	// /sbin/docker-init, which cannot be created under a read-only /usr.
	NoInit bool

	mu       sync.Mutex
	cleanups []func()
}

func (r *Run) Mount(spec string) { r.Mounts = append(r.Mounts, "-v", spec) }
func (r *Run) Env(kv string)     { r.AutoEnv = append(r.AutoEnv, "-e", kv) }
func (r *Run) Tag(t ...string)   { r.Tags = append(r.Tags, t...) }

// OnExit registers f to run when the launcher exits, whichever way. An app that registers anything
// keeps the launcher alive as the container's parent instead of exec'ing docker. The returned
// function runs f now, once, and unregisters it.
func (r *Run) OnExit(f func()) (done func()) {
	var once sync.Once
	g := func() { once.Do(f) }
	r.mu.Lock()
	r.cleanups = append(r.cleanups, g)
	r.mu.Unlock()
	return g
}

func (r *Run) keepParent() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cleanups) > 0
}

func (r *Run) cleanup() {
	r.mu.Lock()
	cs := r.cleanups
	r.mu.Unlock()
	for i := len(cs) - 1; i >= 0; i-- {
		cs[i]()
	}
}

// ExpandTilde replaces a leading ~ with $HOME.
func ExpandTilde(p string) string {
	if strings.HasPrefix(p, "~") {
		return os.Getenv("HOME") + p[1:]
	}
	return p
}

// Canonical resolves p like readlink -f: absolute, with every symlink resolved.
func Canonical(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// StateRoot is $XDG_DATA_HOME/app-sandbox.
func StateRoot() string {
	return filepath.Join(envOr("XDG_DATA_HOME", filepath.Join(os.Getenv("HOME"), ".local", "share")), "app-sandbox")
}

// CacheDir is $XDG_CACHE_HOME/app-sandbox.
func CacheDir() string {
	return filepath.Join(envOr("XDG_CACHE_HOME", filepath.Join(os.Getenv("HOME"), ".cache")), "app-sandbox")
}

// ConfigDir is $XDG_CONFIG_HOME/app-sandbox.
func ConfigDir() string {
	return filepath.Join(envOr("XDG_CONFIG_HOME", filepath.Join(os.Getenv("HOME"), ".config")), "app-sandbox")
}
