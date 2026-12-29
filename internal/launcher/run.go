package launcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/spf13/pflag"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/ids"
	"app-sandbox/internal/msg"
	"app-sandbox/internal/pick"
	"app-sandbox/internal/profile"
	"app-sandbox/internal/seal"
)

// NewCore sets the defaults, from the environment, for app name in appDir.
func NewCore(name, appDir string) *Core {
	gwMode, gwSet := os.LookupEnv("APP_SANDBOX_BRIDGE_GATEWAY_MODE")
	if !gwSet {
		// Docker (27+) drops packets addressed to a container unless they arrive on its own
		// bridge, which kills replies routed in from the bridge's egress. "routed" turns that
		// off; "" leaves docker's default.
		gwMode = "routed"
	}
	_, allowedFileSet := os.LookupEnv("APP_SANDBOX_ALLOWED_IPS_FILE")
	return &Core{
		App:               name,
		AppDir:            appDir,
		StateRoot:         StateRoot(),
		Net:               os.Getenv("APP_SANDBOX_NET"),
		Bridge:            envOr("APP_SANDBOX_BRIDGE", "br-sandbox"),
		BridgeSubnet:      os.Getenv("APP_SANDBOX_BRIDGE_SUBNET"),
		BridgeIPRange:     os.Getenv("APP_SANDBOX_BRIDGE_IP_RANGE"),
		BridgeGatewayMode: gwMode,
		AllowedIPs:        os.Getenv("APP_SANDBOX_ALLOWED_IPS"),
		AllowedIPsFile:    envOr("APP_SANDBOX_ALLOWED_IPS_FILE", filepath.Join(ConfigDir(), "allowed-ips")),
		ProfileName:       envOr("APP_SANDBOX_PROFILE", "default"),
		profileGiven:      os.Getenv("APP_SANDBOX_PROFILE") != "",
		IPCheck:           true,
		useBridge:         true,
		runAfterBuild:     true,
		HostUID:           os.Getuid(),
		HostGID:           os.Getgid(),
		bridgeSet:         os.Getenv("APP_SANDBOX_BRIDGE") != "",
		subnetSet:         os.Getenv("APP_SANDBOX_BRIDGE_SUBNET") != "",
		ipRangeSet:        os.Getenv("APP_SANDBOX_BRIDGE_IP_RANGE") != "",
		gwModeSet:         gwSet,
		allowedSet:        os.Getenv("APP_SANDBOX_ALLOWED_IPS") != "" || allowedFileSet,
	}
}

// pickProfile asks for the profile, on the terminal, and writes the config of a new one.
func (c *Core) pickProfile(app App) error {
	rows := profile.Summaries(c.StateRoot, ConfigDir(), c.AllApps)
	confPath := func(n string) string { return profile.ConfigPath(ConfigDir(), n) }
	a := pick.Asker{In: os.Stdin, Out: os.Stderr, Discover: func(bridge, subnet string, progress func(int, []seal.Exit)) ([]seal.Exit, error) {
		return c.discoverExits(app, bridge, subnet, progress)
	}}
	name, cfg, err := a.Profile(c.App, c.Bridge, rows, confPath)
	if errors.Is(err, pick.ErrInterrupted) {
		return ExitError{Code: 130}
	}
	if err != nil {
		return err
	}
	if cfg != nil {
		path, err := profile.WriteConfig(ConfigDir(), name, *cfg)
		if err != nil {
			return err
		}
		msg.Info("wrote %s", path)
	}
	c.ProfileName = name
	return nil
}

// discoverExits finds the exits of a sandbox on bridge, for a new profile's allowlist. It is the
// only part of the survey that touches docker or the network: the image is built if missing, the
// bridge's docker network created, and ip-api.com asked from a throwaway container on it.
func (c *Core) discoverExits(app App, bridge, subnet string, progress func(int, []seal.Exit)) ([]seal.Exit, error) {
	d, err := c.findDocker()
	if err != nil {
		return nil, err
	}
	if !d.ImageExists(c.Image) {
		msg.Info("image %s not found, building it (this takes a few minutes)", c.Image)
		if err := c.buildImage(app); err != nil {
			return nil, err
		}
	}
	b := seal.Bridge{Net: "app-sandbox-" + bridge, Name: bridge, Subnet: subnet, IPRange: c.BridgeIPRange, GatewayMode: c.BridgeGatewayMode}
	if err := b.Ensure(d); err != nil {
		return nil, err
	}
	return seal.DiscoverExits(func() (seal.Exit, error) { return seal.ProbeExit(d, b.Net, c.Image, c.User()) }, progress)
}

func (c *Core) findDocker() (*docker.Docker, error) {
	if c.Docker == nil {
		d, err := docker.Find()
		if err != nil {
			return nil, err
		}
		c.Docker = d
	}
	return c.Docker, nil
}

// buildImage builds c.Image from the app's Dockerfile. The image is the same for every caller: the
// user comes in at run time (see mountUser).
func (c *Core) buildImage(app App) error {
	d, err := c.findDocker()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(c.AppDir, "Dockerfile")); err != nil {
		return fmt.Errorf("no Dockerfile in %s", c.AppDir)
	}
	build := append([]string{"build"}, app.BuildArgs()...)
	if b, ok := app.(Based); ok {
		image, dir, args, err := b.Base()
		if err != nil {
			return err
		}
		if !d.ImageExists(image) {
			msg.Info("base image %s not found, building it first (this takes a few minutes)", image)
			if err := run(d.Command(append(append([]string{"build"}, args...), "-t", image, dir)...)); err != nil {
				return err
			}
		}
		build = append(build, "--build-arg", "BASE="+image)
	}
	if err := run(d.Command(append(build, "-t", c.Image, c.AppDir)...)); err != nil {
		return err
	}
	c.built = true
	return nil
}

// resolveNetwork fills in, from the profile's config, every network setting that neither a flag
// nor the environment gave.
func (c *Core) resolveNetwork(cfg profile.Config) {
	for _, f := range []struct {
		set bool
		v   *string
		dst *string
	}{
		{c.bridgeSet, cfg.Bridge, &c.Bridge},
		{c.subnetSet, cfg.BridgeSubnet, &c.BridgeSubnet},
		{c.ipRangeSet, cfg.BridgeIPRange, &c.BridgeIPRange},
		{c.gwModeSet, cfg.BridgeGatewayMode, &c.BridgeGatewayMode},
	} {
		if !f.set && f.v != nil {
			*f.dst = *f.v
		}
	}
	c.ProfileConfig = cfg
}

// describeProfileConfig says what the profile's config set, and which of it a flag or the
// environment overrode.
func (c *Core) describeProfileConfig() string {
	cfg := c.ProfileConfig
	var parts []string
	for _, f := range []struct {
		name string
		set  bool
		v    *string
	}{
		{"bridge", c.bridgeSet, cfg.Bridge},
		{"bridge-subnet", c.subnetSet, cfg.BridgeSubnet},
		{"bridge-ip-range", c.ipRangeSet, cfg.BridgeIPRange},
		{"bridge-gateway-mode", c.gwModeSet, cfg.BridgeGatewayMode},
	} {
		if f.v == nil {
			continue
		}
		p := f.name + " " + orDefault(*f.v, "(docker default)")
		if f.set {
			p += " (overridden)"
		}
		parts = append(parts, p)
	}
	if n := len(cfg.Allowed); n > 0 {
		p := fmt.Sprintf("%d allowed exits", n)
		if c.allowedSet {
			p += " (overridden by $APP_SANDBOX_ALLOWED_IPS*)"
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "no settings"
	}
	return strings.Join(parts, ", ")
}

// allowed is the exit allowlist: $APP_SANDBOX_ALLOWED_IPS or an explicit
// $APP_SANDBOX_ALLOWED_IPS_FILE, else the profile's allow entries, else the default file.
func (c *Core) allowed() ([]seal.Allowed, error) {
	if !c.allowedSet && len(c.ProfileConfig.Allowed) > 0 {
		return c.ProfileConfig.Allowed, nil
	}
	return seal.LoadAllowed(c.AllowedIPs, ExpandTilde(c.AllowedIPsFile))
}

// User is the --user value for every container: the caller's uid:gid.
func (c *Core) User() string { return fmt.Sprintf("%d:%d", c.HostUID, c.HostGID) }

// Main runs app with its arguments, those before its name included; fs holds the shared flags (o)
// and the app's. It returns only on failure, on ErrDone or ErrHelp, or when the container ran as a
// child; otherwise it execs docker.
func Main(c *Core, app App, o *Options, fs *pflag.FlagSet, args []string) error {
	c.Image = app.DefaultImage()
	c.Profiles = profile.New(c.StateRoot, ConfigDir(), c.App, app.Profile())
	r := &Run{}
	defer r.cleanup()
	stopSignals := cleanupOnSignal(r)
	defer stopSignals()

	if err := c.Parse(app, o, fs, args); err != nil {
		return err
	}
	if c.listProfiles {
		c.Profiles.List(os.Stdout)
		return ErrDone
	}
	// No profile on the command line or in the environment: ask, if someone is there to answer.
	if !c.profileGiven && isTerminal(0) && isTerminal(2) {
		if err := c.pickProfile(app); err != nil {
			return err
		}
	}
	// Before the name becomes a path under the config dir.
	if !ids.IsPlausibleID(c.ProfileName) {
		return fmt.Errorf("not a usable profile name: %s", c.ProfileName)
	}
	cfg, err := profile.LoadConfig(ConfigDir(), c.ProfileName)
	if err != nil {
		return err
	}
	c.resolveNetwork(cfg)
	if cfg.Path != "" {
		msg.Info("profile %s: %s (%s)", c.ProfileName, c.describeProfileConfig(), cfg.Path)
	}

	// The default network is the host bridge. An explicit --net / $APP_SANDBOX_NET takes its
	// place; --no-bridge falls back to docker's own bridge network.
	if c.Net == "" {
		if c.useBridge {
			c.Net = "app-sandbox-" + c.Bridge
			c.BridgeAttached = true
		} else {
			c.Net = "bridge"
		}
	}

	if err := app.Validate(c); err != nil {
		return err
	}

	d, err := c.findDocker()
	if err != nil {
		return err
	}

	// --- image ---
	if !c.doBuild && !d.ImageExists(c.Image) {
		msg.Info("image %s not found, building it (this takes a few minutes)", c.Image)
		c.doBuild = true
	}
	if c.doBuild {
		if !c.built {
			if err := c.buildImage(app); err != nil {
				return err
			}
		}
		if !c.runAfterBuild {
			return ErrDone
		}
	}
	// Images used to be built for one caller's ids, and labelled with them. One still runs (the
	// mounted passwd wins), but its home belongs to whoever built it.
	if uid := d.ImageLabel(c.Image, "sandbox.uid"); uid != "" {
		msg.Warn("image %s was built for uid %s by an older version of %s;", c.Image, uid, msg.Prog)
		msg.Warn("run '%s --build' to replace it with one that serves every user.", msg.Prog)
	}

	// --- network ---
	// Before the clone and the mounts, so a refusal costs nothing. It needs the image (for curl),
	// hence after the build.
	if c.BridgeAttached {
		b := seal.Bridge{Net: c.Net, Name: c.Bridge, Subnet: c.BridgeSubnet, IPRange: c.BridgeIPRange, GatewayMode: c.BridgeGatewayMode}
		if err := b.Ensure(d); err != nil {
			return err
		}
	}
	for _, a := range c.DockerExtra {
		if IsNetworkArg(a) {
			msg.Warn("--docker-arg %s overrides the sandbox network; the exit-IP check ran against '%s', not that.", a, c.Net)
		}
	}
	if c.IPCheck {
		if c.Net == "none" {
			msg.Warn("--net none: no exit to check, skipping the exit-IP check")
		} else {
			allowed, err := c.allowed()
			if err != nil {
				return err
			}
			exit, err := seal.CheckExitIP(d, c.Net, c.Image, c.User(), allowed)
			if err != nil {
				return err
			}
			c.ExitIP, c.ExitCity, c.ExitTZ = exit.IP, exit.City, exit.TZ
		}
	}

	// --- profile ---
	needBind, err := c.Profiles.CheckBinding(c.ProfileName, c.ExitCity, c.Net, c.rebind)
	if err != nil {
		return err
	}
	c.ProfileDir = c.Profiles.Dir(c.ProfileName)
	mounts, err := c.Profiles.Prepare(c.ProfileName, ContainerHome)
	if err != nil {
		return err
	}
	r.Mounts = append(r.Mounts, mounts...)
	if app.Exclusive() {
		if running := d.Running("label=sandbox.app="+c.App, "label=sandbox.profile="+c.ProfileName); running != "" {
			return fmt.Errorf("profile %s is already open in %s", c.ProfileName, running)
		}
	}
	r.Tag("profile:" + c.ProfileName)

	// --- the user ---
	if err := c.mountUser(d, r); err != nil {
		return err
	}

	// --- the app: mounts, credentials, command ---
	if err := app.Prepare(c, r); err != nil {
		return err
	}
	if r.Name == "" || r.Workdir == "" || len(r.Cmd) == 0 {
		return fmt.Errorf("app %s did not set its container name, workdir and command", c.App)
	}

	// The runtime dir (podman's state, the Wayland and pulse sockets) is the caller's, like the
	// host's; nothing creates it without a login session.
	crun := RuntimeDir(c)
	r.Security = append(r.Security, "--tmpfs", fmt.Sprintf("%s:rw,mode=0700,uid=%d,gid=%d", crun, c.HostUID, c.HostGID))
	r.Env("XDG_RUNTIME_DIR=" + crun)

	// A fork bomb stays in here. Threads count, so leave room for make -j and Go;
	// --docker-arg --pids-limit=N comes later and wins.
	r.Security = append(r.Security, "--pids-limit", "4096")

	if c.BridgeAttached {
		r.Tag("bridge:" + c.Bridge)
	} else if c.Net != "bridge" {
		r.Tag("net:" + c.Net)
	}
	if c.ExitIP != "" {
		r.Tag("exit-ip:ok", "city:"+strings.Map(func(r rune) rune {
			if strings.ContainsRune(" \t\n\v\f\r", r) {
				return '_'
			}
			return r
		}, c.ExitCity), "tz:"+c.ExitTZ)
	}
	r.Env("APP_SANDBOX_FLAGS=" + strings.Join(r.Tags, " "))
	if r.Announce {
		msg.Info("%s", strings.Join(r.Tags, " "))
	}
	for _, v := range []string{"TERM", "COLORTERM"} {
		if val := os.Getenv(v); val != "" {
			r.Env(v + "=" + val)
		}
	}
	// The exit city's timezone wins over the host's TZ.
	if c.ExitTZ != "" {
		r.Env("TZ=" + c.ExitTZ)
	} else if tz := os.Getenv("TZ"); tz != "" {
		r.Env("TZ=" + tz)
	}

	argv := c.runArgv(r, os.Getpid(), isTerminal(0) && isTerminal(1))

	if needBind {
		if err := c.Profiles.Bind(c.ProfileName, c.ExitCity, c.ExitTZ); err != nil {
			return err
		}
	}

	if !r.keepParent() {
		stopSignals()
		return syscall.Exec(d.Path, argv, os.Environ())
	}
	// Something has to be cleaned up after the container (claude --ssh-hosts: the dedicated
	// agent), so docker runs as a child.
	return runChild(d.Path, argv, stopSignals)
}

// runArgv is the final docker run command line. AutoEnv comes before the user's -e flags: docker
// keeps the LAST occurrence of a duplicate key, so this is what makes an explicit -e override the
// launcher's own value rather than the other way round.
func (c *Core) runArgv(r *Run, pid int, tty bool) []string {
	// Always keep stdin attached (so `echo cmd | sandbox claude-code --shell` works), but only
	// allocate a TTY when we actually have one (so `... -p ... | jq` works too).
	argv := []string{"docker", "run", "--rm", "-i"}
	if !r.NoInit {
		argv = append(argv, "--init")
	}
	if tty {
		argv = append(argv, "-t")
	}
	argv = append(argv,
		"--user", c.User(),
		"--hostname", "app-sandbox",
		"--name", fmt.Sprintf("sandbox-%s-%s-%d", c.App, r.Name, pid),
		"--label", "sandbox.app="+c.App,
		"--label", "sandbox.profile="+c.ProfileName,
		"--network", c.Net,
		"-e", "HOME="+ContainerHome,
		"-w", r.Workdir)
	argv = append(argv, r.Security...)
	argv = append(argv, r.Mounts...)
	argv = append(argv, r.AutoEnv...)
	argv = append(argv, c.envFlags...)
	argv = append(argv, c.DockerExtra...)
	argv = append(argv, c.Image)
	return append(argv, r.Cmd...)
}

// IsNetworkArg reports whether a raw docker argument would replace the container's network.
func IsNetworkArg(a string) bool {
	for _, f := range []string{"--network", "--net"} {
		if a == f || strings.HasPrefix(a, f+"=") {
			return true
		}
	}
	return false
}

// run runs a command whose output the user sees; its failure ends the launcher with its status.
func run(cmd *exec.Cmd) error {
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ExitError{Code: exitCode(ee.ProcessState)}
	}
	return err
}

func exitCode(ps *os.ProcessState) int {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// cleanupOnSignal runs r's cleanups and exits when the launcher is interrupted before the
// container starts. The returned function stops that.
func cleanupOnSignal(r *Run) (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case s := <-ch:
			r.cleanup()
			os.Exit(128 + int(s.(syscall.Signal)))
		case <-done:
		}
	}()
	var stopped bool
	return func() {
		if !stopped {
			stopped = true
			signal.Stop(ch)
			close(done)
		}
	}
}

// runChild runs docker and waits for it. SIGINT reaches docker from the terminal, so the parent
// only swallows it; TERM and HUP are passed on, and end the launcher with 143 as the shell
// launcher's trap did. The deferred cleanups in Main run on the way out.
// stopPrevious ends the pre-start signal handling once this one is in place.
func runChild(path string, argv []string, stopPrevious func()) error {
	cmd := exec.Command(path, argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	stopPrevious()
	if err := cmd.Start(); err != nil {
		signal.Stop(ch)
		return err
	}
	var terminated atomic.Bool
	go func() {
		for s := range ch {
			if s == syscall.SIGINT {
				continue
			}
			terminated.Store(true)
			cmd.Process.Signal(s)
		}
	}()
	err := cmd.Wait()
	signal.Stop(ch)
	close(ch)
	if terminated.Load() {
		return ExitError{Code: 143}
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ExitError{Code: exitCode(ee.ProcessState)}
	}
	return err
}

// isTerminal reports whether fd is a terminal (TCGETS succeeds), which /dev/null, unlike a
// ModeCharDevice test, is not.
func isTerminal(fd uintptr) bool {
	var t syscall.Termios
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCGETS, uintptr(unsafe.Pointer(&t)))
	return e == 0
}
