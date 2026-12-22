package launcher

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func itoa(n int) string { return strconv.Itoa(n) }

// TakeValue handles an option with a value, given as "--opt VALUE" or "--opt=VALUE". It reports
// whether args[0] is that option, the value, and how many arguments it consumed.
func TakeValue(args []string, names ...string) (val string, n int, ok bool, err error) {
	a := args[0]
	for _, name := range names {
		if a == name {
			if len(args) < 2 {
				return "", 0, true, fmt.Errorf("%s requires an argument", a)
			}
			return args[1], 2, true, nil
		}
		if strings.HasPrefix(name, "--") && strings.HasPrefix(a, name+"=") {
			return a[len(name)+1:], 1, true, nil
		}
	}
	return "", 0, false, nil
}

// parse handles the core's options and hands everything else to the app.
func (c *Core) parse(app App, args []string) error {
	for len(args) > 0 {
		a := args[0]
		n := 1
		switch a {
		case "--rebind":
			c.rebind = true
		case "--list-profiles":
			c.listProfiles = true
		case "--no-bridge":
			c.useBridge = false
		case "--no-ip-check":
			c.IPCheck = false
		case "--build":
			c.doBuild = true
		case "--no-run":
			c.runAfterBuild = false
		case "-h", "--help":
			app.Usage(os.Stdout, c)
			return ErrDone
		case "--":
			c.AppArgs = append(c.AppArgs, args[1:]...)
			return nil
		default:
			var ok bool
			var err error
			n, ok, err = c.parseValue(args)
			if err != nil {
				return err
			}
			if !ok {
				if n, err = app.ParseArg(c, args); err != nil {
					return err
				}
			}
		}
		args = args[n:]
	}
	return nil
}

func (c *Core) parseValue(args []string) (int, bool, error) {
	for _, o := range []struct {
		names []string
		set   func(string) error
	}{
		{[]string{"--profile"}, c.setAppProfile},
		{[]string{"-e", "--env"}, func(v string) error { c.envFlags = append(c.envFlags, "-e", v); return nil }},
		{[]string{"--net"}, func(v string) error { c.Net = v; return nil }},
		{[]string{"--bridge"}, func(v string) error { c.Bridge, c.bridgeSet = v, true; return nil }},
		{[]string{"--image"}, func(v string) error { c.Image = v; return nil }},
		{[]string{"--docker-arg"}, func(v string) error { c.DockerExtra = append(c.DockerExtra, v); return nil }},
	} {
		v, n, ok, err := TakeValue(args, o.names...)
		if err != nil || ok {
			if ok && err == nil {
				err = o.set(v)
			}
			return n, ok, err
		}
	}
	return 0, false, nil
}

// setAppProfile is the app-level --profile. With a top-level one given too, it may only repeat it.
func (c *Core) setAppProfile(v string) error {
	if c.profileFlag && v != c.ProfileName {
		return fmt.Errorf("--profile given twice (%s before the app, %s after it)", c.ProfileName, v)
	}
	c.ProfileName, c.profileGiven = v, true
	return nil
}
