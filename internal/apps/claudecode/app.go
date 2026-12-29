// Package claudecode runs Claude Code in an ephemeral container.
//
//   - $PWD is mounted at /projects/<name>; that stable in-container path is what makes session
//     history (and therefore --resume) survive across containers.
//   - Given a repo URL instead, a persistent clone under $APP_SANDBOX_INSTANCE_ROOT is mounted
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
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"app-sandbox/internal/ids"
	"app-sandbox/internal/launcher"
	"app-sandbox/internal/msg"
	"app-sandbox/internal/profile"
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

func New() launcher.App { return NewApp() }

// NewApp is New for an app that builds on this one (browseros).
func NewApp() *App {
	return &App{
		netrcFile:  envOr("APP_SANDBOX_NETRC", filepath.Join(launcher.ConfigDir(), "netrc")),
		positional: true,
	}
}

// Containers reports --containers, which runs the container without seccomp and AppArmor.
func (a *App) Containers() bool { return a.containers }

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func (a *App) DefaultImage() string {
	return envOr("APP_SANDBOX_CLAUDE_CODE_IMAGE", "app-sandbox-claude-code:latest")
}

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
		a.instanceRoot = envOr("APP_SANDBOX_INSTANCE_ROOT", filepath.Join(c.StateRoot, "instances"))
	}
	return a.instanceRoot
}

func (a *App) Help() (string, string) {
	p := msg.Prog + " claude-code"
	return "Claude Code with a full dev toolchain", fmt.Sprintf(`Usage: %[1]s [flags] [claude args...]
       %[1]s [flags] <repo-url> [instance-id] [claude args...]

Runs Claude Code in an ephemeral Docker container. The current directory is
mounted at %[2]s/<name> and becomes the working directory. Given a repo
URL, a persistent clone is used as the project instead and $PWD is not mounted.

Repo instances:
  <repo-url> [id]         Clone the repo into the instance root and work there.
                          Default id is the repo name. Running it again reuses
                          that tree exactly as you left it. The id is also the
                          session-history key, so --resume works across runs.

Instances are cloned on the host, so your ssh config, known_hosts and credential
helpers apply — and '--net none' still gets you a populated tree.

Git: no credential is forwarded by default, so the sandbox cannot push. --git
forwards $SSH_AUTH_SOCK (fetch and push); --git-ro forwards a netrc holding a
token you scoped to reads on the forge; --ssh-hosts resolves the hosts with
'ssh -G' and loads only their keys into a dedicated agent.

Everything else is forwarded verbatim to claude, so these work as expected:
  %[1]s --resume
  %[1]s -c
  %[1]s -p 'summarise this repo'
Positional arguments are only inspected before the first forwarded one, so
  %[1]s -p 'https://example.com/a/b is down'   # a prompt, not a clone
  %[1]s --model opus                           # 'opus' is never an instance id
Use -- to stop sandbox option parsing and forward the rest untouched.

Environment:
  APP_SANDBOX_CLAUDE_CODE_IMAGE (default: %[3]s)
  APP_SANDBOX_INSTANCE_ROOT (default: %[4]s)
  APP_SANDBOX_NETRC (default: %[5]s)`, p, projectRoot, a.DefaultImage(),
		envOr("APP_SANDBOX_INSTANCE_ROOT", filepath.Join(launcher.StateRoot(), "instances")), a.netrcFile)
}

func (a *App) Flags(fs *pflag.FlagSet) {
	fs.StringArrayVarP(&a.extraMounts, "mount", "m", nil, "mount `DIR[:NAME]` at "+projectRoot+"/NAME too, passed to claude as --add-dir (repeatable)")
	fs.StringVarP(&a.workdirName, "workdir", "w", "", "`NAME` for the $PWD mount (default: basename $PWD); it is the session-history key")
	fs.BoolVar(&a.forwardAgent, "git", false, "forward $SSH_AUTH_SOCK: fetch and push (and the --git-ro netrc, if present)")
	fs.Var(gitRO{a}, "git-ro", "forward a netrc holding a token scoped to reads on the forge (not combinable with --git)")
	fs.Lookup("git-ro").NoOptDefVal = defaultNetrc
	fs.BoolVar(&a.containers, "containers", false, "let rootless buildah and podman run inside; lifts seccomp, AppArmor and /proc masking")
	fs.Func("ssh-hosts", "make ssh hosts `H[,H...]` usable, with an agent holding only their keys (repeatable)", a.addSSHHosts)
	fs.BoolVar(&a.yolo, "yolo", false, "add --dangerously-skip-permissions")
	fs.BoolVar(&a.useShell, "shell", false, "start an interactive bash shell instead of claude")
	fs.FuncP("instance", "i", "select an existing instance `ID` unambiguously", func(v string) error {
		a.instanceID = ids.Sanitize(v)
		if !ids.IsPlausibleID(a.instanceID) {
			return fmt.Errorf("not a usable instance id: %s", v)
		}
		return nil
	})
	fs.Func("repo", "give the repo `URL` unambiguously (skips detection)", func(v string) error {
		if a.repoURL != "" {
			return fmt.Errorf("repo given twice (%s and %s)", a.repoURL, v)
		}
		a.repoURL = v
		return nil
	})
	fs.StringVar(&a.repoBranch, "branch", "", "branch `NAME` to check out (initial clone only)")
	fs.BoolVar(&a.doPull, "pull", false, "fetch and fast-forward first; refuses a dirty, detached or diverged tree")
	fs.BoolVar(&a.doList, "list-instances", false, "list instances and exit")
	fs.Func("rm-instance", "delete instance `ID` and exit; refuses unpushed or uncommitted work without --force", func(v string) error {
		a.rmInstance = ids.Sanitize(v)
		return nil
	})
	fs.BoolVar(&a.force, "force", false, "with --rm-instance: delete anyway")
}

// gitRO is --git-ro[=FILE]: alone it forwards the default netrc, with a value that file.
type gitRO struct{ a *App }

// defaultNetrc is what --git-ro alone passes, and what its help shows as the default.
const defaultNetrc = "$APP_SANDBOX_NETRC"

func (g gitRO) String() string { return "" }

// Type is empty so the help shows --git-ro[=$APP_SANDBOX_NETRC] and no value name.
func (g gitRO) Type() string { return "" }

func (g gitRO) Set(v string) error {
	g.a.useNetrc = true
	if v != defaultNetrc {
		g.a.netrcSrc = v
	}
	return nil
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

// Arg takes the positional arguments, [<repo-url>] [<instance-id>]. Only tokens that arrive
// before anything has been forwarded are candidates — once a claude argument has been seen,
// everything after it is forwarded too. That is what keeps '-p https://…' and '--model opus'
// working, and it makes the rule statable in one line: the repo and its id come first, or you use
// --repo/-i. What is not ours is forwarded to claude.
func (a *App) Arg(c *launcher.Core, args []string) (int, error) {
	arg := args[0]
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
	return 1, nil
}
