// Package claudecode runs Claude Code in an ephemeral container.
//
//   - $PWD is mounted at /projects/<name>; that stable in-container path is what makes session
//     history (and therefore --resume) survive across containers.
//   - Given a repo URL instead, a persistent clone under $CLAUDE_SANDBOX_INSTANCE_ROOT is mounted
//     at /projects/<instance-id> and becomes the project. The instance id is the durable handle:
//     same clone, same session history, new container.
//   - The container runs as the calling user's uid:gid, so files it writes into mounted projects
//     stay owned by you on the host.
//   - The container itself is --rm and holds no state. Everything persistent lives in the profile
//     — the sandbox's own Claude Code config, never the host's ~/.claude — and the instance root,
//     which are bind-mounted in.
package claudecode

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"claude-sandbox/internal/ids"
	"claude-sandbox/internal/launcher"
	"claude-sandbox/internal/msg"
	"claude-sandbox/internal/profile"
)

const (
	home        = launcher.ContainerHome
	projectRoot = launcher.ProjectRoot
)

type App struct {
	instanceRoot string
	netrcFile    string

	yolo         bool
	useShell     bool
	forwardAgent bool   // --git: forward the ssh agent, i.e. allow writes to remotes
	useNetrc     bool   // --git-ro: forward a netrc the forge has scoped to reads
	netrcSrc     string // --git-ro=FILE overriding netrcFile
	containers   bool   // --containers: let buildah/podman build and run images
	workdirName  string

	repoURL     string
	repoBranch  string
	instanceID  string
	instanceDir string
	doPull      bool
	doList      bool
	rmInstance  string
	force       bool
	positional  bool // cleared once anything has been forwarded to claude

	extraMounts []string // DIR[:NAME] specs
	sshHosts    []string // --ssh-hosts, validated
}

func New() launcher.App {
	return &App{
		netrcFile:  envOr("CLAUDE_SANDBOX_NETRC", filepath.Join(launcher.ConfigDir(), "netrc")),
		positional: true,
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func (a *App) DefaultImage() string { return envOr("CLAUDE_SANDBOX_IMAGE", "claude-sandbox:latest") }

// Profile: a Claude Code config of the sandbox's own, not the host's ~/.claude: that directory and
// ~/.claude.json name hooks, MCP servers and a statusLine that the host's claude runs, so a
// writable mount of them would let the sandbox put commands on the host. It holds the sandbox's
// login.
func (a *App) Profile() []profile.Entry {
	return []profile.Entry{{Kind: profile.Dir, Rel: ".claude"}, {Kind: profile.File, Rel: ".claude.json", Seed: "{}"}}
}
func (a *App) Exclusive() bool     { return false }
func (a *App) BuildArgs() []string { return nil }

// root is the instance root; it depends on the core's state root, so it is resolved on first use.
func (a *App) root(c *launcher.Core) string {
	if a.instanceRoot == "" {
		a.instanceRoot = envOr("CLAUDE_SANDBOX_INSTANCE_ROOT", filepath.Join(c.StateRoot, "instances"))
	}
	return a.instanceRoot
}

func (a *App) Usage(w io.Writer, c *launcher.Core) {
	p := msg.Prog
	fmt.Fprintf(w, `Usage: %[1]s [sandbox options] [claude args...]
       %[1]s [sandbox options] <repo-url> [instance-id] [claude args...]

Runs Claude Code in an ephemeral Docker container. The current directory is
mounted at %[2]s/<name> and becomes the working directory. Given a repo
URL, a persistent clone is used as the project instead and $PWD is not mounted.

Sandbox options:
  -m, --mount DIR[:NAME]  Also mount DIR at %[2]s/NAME (default NAME =
                          basename of DIR). Repeatable. Each extra mount is
                          passed to claude as --add-dir.
  -w, --workdir NAME      Name for the $PWD mount (default: basename $PWD).
                          This name is the session-history key — change it and
                          --resume no longer sees the old sessions.
      --git               Forward $SSH_AUTH_SOCK, letting the sandbox reach git
                          remotes. Off by default: with no agent there is no
                          credential in the container at all, so it cannot push
                          — review on the host and push from there. Forwarding
                          is all-or-nothing, so this re-enables fetch too.
                          The --git-ro netrc is forwarded as well, if present.
      --git-ro[=FILE]     Forward a read-only HTTPS credential instead. FILE is
                          a netrc holding a token you scoped to reads on the
                          forge (default: $CLAUDE_SANDBOX_NETRC, below). git
                          fetch, git clone and 'go mod download' then reach
                          private repos, and push is refused by the forge. Not
                          combinable with --git, which can push.
      --containers        Let buildah and podman build and run images inside
                          the sandbox, rootless. Lifts Docker's seccomp,
                          AppArmor and /proc masking for this container,
                          keeps setuid working (newuidmap), and gives it
                          throwaway image storage.
      --ssh-hosts H[,H...]
                          Make these ssh hosts usable in the sandbox. Each is
                          resolved with 'ssh -G' on the host (HostName, User,
                          Port); identity files that exist are loaded into a
                          dedicated ssh-agent holding only those keys, whose
                          socket is forwarded. The key files themselves are
                          never mounted. Repeatable. Not combinable with --git.
      --yolo              Add --dangerously-skip-permissions.
      --shell             Start an interactive bash shell instead of claude.
%[3]s
Repo instances:
  <repo-url> [id]         Clone the repo into the instance root and work there.
                          Default id is the repo name. Running it again reuses
                          that tree exactly as you left it. The id is also the
                          session-history key, so --resume works across runs.
  -i, --instance ID       Select an existing instance unambiguously.
      --repo URL          Give the repo URL unambiguously (skips detection).
      --branch NAME       Branch to check out. Initial clone only.
      --pull              Fetch and fast-forward before starting. Refuses a
                          dirty, detached or diverged tree.
      --list-instances    List instances and exit.
      --rm-instance ID    Delete an instance and exit. Refuses to drop
                          uncommitted or unpushed work unless --force.
      --force             With --rm-instance: delete anyway.

Instances are cloned on the host, so your ssh config, known_hosts and credential
helpers apply — and '--net none' still gets you a populated tree.

Everything else is forwarded verbatim to claude, so these work as expected:
  %[1]s --resume
  %[1]s -c
  %[1]s -p 'summarise this repo'
Positional arguments are only inspected before the first forwarded one, so
  %[1]s -p 'https://example.com/a/b is down'   # a prompt, not a clone
  %[1]s --model opus                           # 'opus' is never an instance id
Use -- to stop sandbox option parsing and forward the rest untouched.

Environment:
  CLAUDE_SANDBOX_IMAGE (default: %[4]s)
%[5]s  CLAUDE_SANDBOX_INSTANCE_ROOT (default: %[6]s)
  CLAUDE_SANDBOX_NETRC (default: %[7]s)
`, p, projectRoot, c.CoreOptions(), c.Image, c.CoreEnv(), a.root(c), a.netrcFile)
}

// addSSHHosts takes a comma list. Names go into a generated ssh config, so allow only what a
// hostname or ~/.ssh/config alias can contain.
func (a *App) addSSHHosts(list string) error {
	for _, h := range strings.Split(list, ",") {
		if h == "" {
			continue
		}
		if !sshHostName.MatchString(h) {
			return fmt.Errorf("--ssh-hosts: not a usable host name: %s", h)
		}
		a.sshHosts = append(a.sshHosts, h)
	}
	return nil
}

// ParseArg is called with the arguments from the first one the core did not recognise. What is
// not ours is forwarded to claude.
func (a *App) ParseArg(c *launcher.Core, args []string) (int, error) {
	valued := []struct {
		names []string
		set   func(string) error
	}{
		{[]string{"-m", "--mount"}, func(v string) error { a.extraMounts = append(a.extraMounts, v); return nil }},
		{[]string{"-w", "--workdir"}, func(v string) error { a.workdirName = v; return nil }},
		{[]string{"--ssh-hosts"}, a.addSSHHosts},
		{[]string{"-i", "--instance"}, func(v string) error {
			a.instanceID = ids.Sanitize(v)
			if !ids.IsPlausibleID(a.instanceID) {
				return fmt.Errorf("not a usable instance id: %s", v)
			}
			return nil
		}},
		{[]string{"--repo"}, func(v string) error {
			if a.repoURL != "" {
				return fmt.Errorf("repo given twice (%s and %s)", a.repoURL, v)
			}
			a.repoURL = v
			return nil
		}},
		{[]string{"--branch"}, func(v string) error { a.repoBranch = v; return nil }},
		{[]string{"--rm-instance"}, func(v string) error { a.rmInstance = ids.Sanitize(v); return nil }},
	}
	for _, o := range valued {
		if v, n, ok, err := launcher.TakeValue(args, o.names...); ok {
			if err == nil {
				err = o.set(v)
			}
			return n, err
		}
	}
	arg := args[0]
	switch {
	case arg == "--pull":
		a.doPull = true
	case arg == "--list-instances":
		a.doList = true
	case arg == "--force":
		a.force = true
	case arg == "--git":
		a.forwardAgent = true
	case arg == "--git-ro":
		a.useNetrc = true
	case strings.HasPrefix(arg, "--git-ro="):
		a.useNetrc = true
		a.netrcSrc = strings.TrimPrefix(arg, "--git-ro=")
	case arg == "--containers":
		a.containers = true
	case arg == "--yolo":
		a.yolo = true
	case arg == "--shell":
		a.useShell = true
	default:
		// Positional arguments: [<repo-url>] [<instance-id>]. Only tokens that arrive before
		// anything has been forwarded are candidates — once a claude argument has been seen,
		// everything after it is forwarded too. That is what keeps '-p https://…' and
		// '--model opus' working, and it makes the rule statable in one line: the repo and its
		// id come first, or you use --repo/-i.
		if a.positional && !strings.HasPrefix(arg, "-") {
			if a.repoURL == "" && isGitURL(arg) {
				a.repoURL = arg
				return 1, nil
			}
			if a.instanceID == "" && ids.IsPlausibleID(arg) {
				// With a URL in hand the next bare token is the id by definition. On its own, a
				// token is an id only if that instance already exists; otherwise it is prompt text
				// and must reach claude untouched.
				if a.repoURL != "" || a.instanceExists(c, ids.Sanitize(arg)) {
					a.instanceID = ids.Sanitize(arg)
					return 1, nil
				}
			}
		}
		c.AppArgs = append(c.AppArgs, arg)
		a.positional = false
	}
	return 1, nil
}
