package launcher

import (
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/pflag"
)

func itoa(n int) string { return strconv.Itoa(n) }

// ErrHelp is returned by Main for -h/--help, for the caller to print the command's help.
var ErrHelp = pflag.ErrHelp

// Options are the flags every app shares. They are defined once, on the top-level command, and
// accepted before or after the app's name; Main applies the ones given over the environment.
type Options struct {
	Profile      string
	Rebind       bool
	ListProfiles bool
	Env          []string
	Net          string
	Bridge       string
	NoBridge     bool
	NoIPCheck    bool
	Image        string
	Build        bool
	NoRun        bool
	DockerArgs   []string
}

// Register defines the shared flags on fs.
func (o *Options) Register(fs *pflag.FlagSet) {
	fs.StringVar(&o.Profile, "profile", "", "use profile `NAME` (default $APP_SANDBOX_PROFILE, else asked on a terminal, else default)")
	fs.BoolVar(&o.Rebind, "rebind", false, "re-bind the profile to this run's exit city")
	fs.BoolVar(&o.ListProfiles, "list-profiles", false, "list the profiles (of the app, if one is named) and exit")
	fs.StringArrayVarP(&o.Env, "env", "e", nil, "pass `VAR[=VALUE]` through to the container (repeatable)")
	fs.StringVar(&o.Net, "net", "", "docker network `MODE` (e.g. none), replacing the bridge")
	fs.StringVar(&o.Bridge, "bridge", "", "host bridge `NAME` to attach to (default $APP_SANDBOX_BRIDGE, else br-sandbox)")
	fs.BoolVar(&o.NoBridge, "no-bridge", false, "use docker's own bridge network instead of the host bridge")
	fs.BoolVar(&o.NoIPCheck, "no-ip-check", false, "skip the exit-IP check against the ip=city allowlist (no TZ from the city)")
	fs.StringVar(&o.Image, "image", "", "image `TAG` to use instead of the app's default")
	fs.BoolVar(&o.Build, "build", false, "(re)build the image before running; this is how an app is updated")
	fs.BoolVar(&o.NoRun, "no-run", false, "with --build: build only, do not run")
	fs.StringArrayVar(&o.DockerArgs, "docker-arg", nil, "extra raw `ARG` for 'docker run' (repeatable)")
}

// apply copies the flags given on fs into c. Flags win over the environment, which NewCore read.
func (c *Core) apply(o *Options, fs *pflag.FlagSet) error {
	if fs.Changed("profile") {
		if o.Profile == "" {
			return errors.New("--profile requires a name")
		}
		c.ProfileName, c.profileGiven = o.Profile, true
	}
	if fs.Changed("net") {
		c.Net = o.Net
	}
	if fs.Changed("bridge") {
		c.Bridge, c.bridgeSet = o.Bridge, true
	}
	if fs.Changed("image") {
		c.Image = o.Image
	}
	c.rebind, c.listProfiles = o.Rebind, o.ListProfiles
	c.useBridge, c.IPCheck = !o.NoBridge, !o.NoIPCheck
	c.doBuild, c.runAfterBuild = o.Build, !o.NoRun
	for _, e := range o.Env {
		c.envFlags = append(c.envFlags, "-e", e)
	}
	c.DockerExtra = append(c.DockerExtra, o.DockerArgs...)
	return nil
}

// Parse parses args, those before the app's name included, into c, app and o; fs holds the flags
// of both (see NewFlagSet).
func (c *Core) Parse(app App, o *Options, fs *pflag.FlagSet, args []string) error {
	if err := c.parse(app, fs, args); err != nil {
		return err
	}
	return c.apply(o, fs)
}

// NewFlagSet is the shared flags, bound to o, and app's, in one set.
func NewFlagSet(app App, o *Options) *pflag.FlagSet {
	fs := pflag.NewFlagSet(app.DefaultImage(), pflag.ContinueOnError)
	o.Register(fs)
	app.Flags(fs)
	return fs
}

// parse hands each flag in fs (the shared ones and the app's) to pflag, one at a time, and every
// other token to the app. pflag alone cannot do this: it refuses or drops flags it does not know,
// and an app like claude-code forwards those, in order, to the program it runs.
func (c *Core) parse(app App, fs *pflag.FlagSet, args []string) error {
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	for len(args) > 0 {
		a := args[0]
		switch a {
		case "--":
			c.AppArgs = append(c.AppArgs, args[1:]...)
			return nil
		case "-h", "--help":
			return ErrHelp
		}
		n, ok := flagTokens(fs, args)
		if !ok {
			var err error
			if n, err = app.Arg(c, args); err != nil {
				return err
			}
		} else if err := fs.Parse(args[:n]); err != nil {
			return err
		}
		args = args[n:]
	}
	return nil
}

// flagTokens reports whether args[0] is a flag of fs, and how many tokens it spans. Short flags are
// taken only alone ("-e VAR", not "-eVAR" or "-ce"), so a combined one reaches the app untouched.
// A missing value spans what is there, for pflag to report.
func flagTokens(fs *pflag.FlagSet, args []string) (int, bool) {
	a := args[0]
	var f *pflag.Flag
	switch {
	case strings.HasPrefix(a, "--") && len(a) > 2:
		name, _, hasValue := strings.Cut(a[2:], "=")
		if f = fs.Lookup(name); f == nil {
			return 0, false
		}
		if hasValue {
			return 1, true
		}
	case len(a) == 2 && a[0] == '-' && a[1] != '-':
		if f = fs.ShorthandLookup(a[1:]); f == nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if f.NoOptDefVal != "" || len(args) < 2 {
		return 1, true
	}
	return 2, true
}
