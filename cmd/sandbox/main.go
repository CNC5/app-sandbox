// sandbox — run an app inside an ephemeral, sealed docker container.
//
//	sandbox [flags] <app> [app flags] [app args...]
//	sandbox --list-profiles
//
// The shared flags (profile, network, image, build) are the top-level command's, and are accepted
// after the app's name too. Each app is a subcommand.
//
// See package launcher for the seal and the app contract, and package apps for the apps.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"app-sandbox/internal/apps"
	"app-sandbox/internal/assets"
	"app-sandbox/internal/launcher"
	"app-sandbox/internal/msg"
	"app-sandbox/internal/profile"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "sandbox: cannot locate the executable: %v\n", err)
		return 1
	}
	msg.Prog = filepath.Base(self)

	root := newRoot(mainApp)
	root.SetArgs(args)
	err = root.Execute()
	var ee launcher.ExitError
	switch {
	case err == nil, errors.Is(err, launcher.ErrDone):
		return 0
	case errors.As(err, &ee):
		return ee.Code
	default:
		fmt.Fprintf(os.Stderr, "%s: %s\n", msg.Prog, err)
		return 1
	}
}

// runApp runs an app's command: name, its implementation, the shared options and the command's
// flags, and its arguments, those before the name included.
type runApp func(name string, app launcher.App, o *launcher.Options, cmd *cobra.Command, args []string) error

// newRoot is the top-level command, with a subcommand per app that calls run.
func newRoot(run runApp) *cobra.Command {
	o := &launcher.Options{}
	root := &cobra.Command{
		Use:   msg.Prog + " [flags] <app> [app flags] [app args...]",
		Short: "Run an app in a throwaway, sealed Docker container",
		Long: `Run an app in a throwaway, sealed Docker container: attached to a host bridge, started only if the
exit IP is on the allowlist and geolocates to its city, as your uid:gid with no capabilities.
The flags below are shared by every app and work before or after its name.`,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if o.ListProfiles {
				profile.ListAll(os.Stdout, launcher.StateRoot(), launcher.ConfigDir(), apps.Names())
				return nil
			}
			cmd.Help()
			return launcher.ExitError{Code: 1}
		},
	}
	root.CompletionOptions.DisableDefaultCmd = true
	o.Register(root.PersistentFlags())
	root.Flags().SortFlags = false
	root.PersistentFlags().SortFlags = false

	for _, name := range apps.Names() {
		app, _ := apps.Get(name)
		short, long := app.Help()
		cmd := &cobra.Command{
			Use:   name + " [flags] [args...]",
			Short: short,
			Long:  strings.TrimRight(long, "\n") + "\n\n" + launcher.CoreEnv(),
			// The launcher parses: an app forwards flags it does not know, which pflag cannot.
			DisableFlagParsing: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				err := run(name, app, o, cmd, args)
				if errors.Is(err, launcher.ErrHelp) {
					return cmd.Help()
				}
				return err
			},
		}
		cmd.Flags().SortFlags = false
		app.Flags(cmd.Flags())
		root.AddCommand(cmd)
	}
	return root
}

// mainApp unpacks the app's files and runs it.
func mainApp(name string, app launcher.App, o *launcher.Options, cmd *cobra.Command, args []string) error {
	// apps/<name>/, the app's Dockerfile and files, is embedded in the binary and unpacked here.
	appDir, err := assets.AppDir(launcher.CacheDir(), name)
	if err != nil {
		return err
	}
	msg.Prog += " " + name
	c := launcher.NewCore(name, appDir)
	c.AllApps = apps.Names()
	return launcher.Main(c, app, o, flagSet(cmd), args)
}

// flagSet is the command's own flags and the inherited shared ones, in one set.
func flagSet(cmd *cobra.Command) *pflag.FlagSet {
	fs := pflag.NewFlagSet(cmd.Name(), pflag.ContinueOnError)
	fs.AddFlagSet(cmd.LocalFlags())
	fs.AddFlagSet(cmd.InheritedFlags())
	return fs
}
