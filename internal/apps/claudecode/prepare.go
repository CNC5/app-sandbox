package claudecode

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"claude-sandbox/internal/ids"
	"claude-sandbox/internal/launcher"
	"claude-sandbox/internal/msg"
)

// Prepare clones the instance, mounts the project, decides what git and ssh credentials the
// sandbox gets, and builds the claude command line.
func (a *App) Prepare(c *launcher.Core, r *launcher.Run) error {
	if a.instanceID != "" {
		if err := a.setupInstance(c, r); err != nil {
			return err
		}
	}
	projectSrc, addDirs, err := a.mountProjects(r)
	if err != nil {
		return err
	}
	a.hostConveniences(r, projectSrc)
	netrcPath, agentForwarded, err := a.credentials(r, projectSrc)
	if err != nil {
		return err
	}
	ssh, err := a.setupSSHHosts(r)
	if err != nil {
		return err
	}

	// buildah and podman run rootless: each starts by entering a user namespace (newuidmap, the
	// image's /etc/subuid range) and then mounts image layers inside it. Docker's defaults refuse
	// both steps, so --containers turns three of them off, and leaves them on otherwise:
	//
	//   seccomp=unconfined      the default profile gates unshare(2) and mount(2) on
	//                           CAP_SYS_ADMIN, which this container never has. It is
	//                           all-or-nothing: a profile is an allowlist, so the alternative is
	//                           shipping a copy of Docker's.
	//   apparmor=unconfined     docker-default denies mount outright. Ignored on a host without
	//                           AppArmor; so is label=disable without SELinux.
	//   systempaths=unconfined  `podman run` mounts a fresh /proc for its pid namespace, and the
	//                           kernel refuses that while Docker's masks sit over parts of this one.
	//
	// None of that is a capability: the container user is still the host uid with an empty
	// capability set, and nothing it starts is root outside its user namespace. What does grow is
	// the kernel surface it can reach — a process that is root in its own namespace gets at code
	// paths an unprivileged one cannot — which is why this is a flag and not the default.
	//
	// Image storage goes on an anonymous volume: overlay cannot use the container's own overlayfs
	// root as an upper layer, and --rm deletes the volume with the container, so pulled and built
	// images go the same way as everything else.
	if a.containers {
		r.Security = append(r.Security,
			"--security-opt", "seccomp=unconfined",
			"--security-opt", "apparmor=unconfined",
			"--security-opt", "label=disable",
			"--security-opt", "systempaths=unconfined")
		r.Mount(home + "/.local/share/containers")
	} else {
		// Nothing in the default sandbox needs a capability or a setuid binary, so take both
		// away. --containers cannot: newuidmap is setuid root.
		r.Security = append(r.Security, "--cap-drop", "ALL", "--security-opt", "no-new-privileges")
	}

	// What the session can reach, for claude-sandbox-statusline. Tags describe what was
	// forwarded, not what was asked for: --git with a dead agent socket but a netrc can only do
	// what the netrc allows, so it reads git-ro.
	if agentForwarded {
		r.Tag("git")
	} else {
		if netrcPath != "" {
			r.Tag("git-ro")
		}
		// Tags are whitespace-separated for the statusline, so keep paths to one word.
		if len(ssh.hosts) > 0 {
			r.Tag("ssh(" + strings.Join(ssh.hosts, ",") + ")")
		}
		if len(ssh.idPaths) > 0 {
			var paths []string
			for _, p := range ssh.idPaths {
				if h := os.Getenv("HOME"); h != "" && strings.HasPrefix(p, h) {
					p = "~" + p[len(h):]
				}
				paths = append(paths, p)
			}
			r.Tag("identities(" + oneWord(strings.Join(paths, ",")) + ")")
		}
		if netrcPath == "" && len(ssh.idHosts) == 0 {
			r.Tag("no-git")
		}
	}
	if a.containers {
		r.Tag("containers")
	}
	if a.yolo {
		r.Tag("yolo")
	}

	if a.useShell {
		r.Cmd = []string{"bash", "-l"}
	} else {
		// --settings rather than the mounted ~/.claude/settings.json, which the host's own claude
		// reads too. The script runs a statusLine of yours after its own.
		r.Cmd = []string{"claude", "--settings", `{"statusLine":{"type":"command","command":"claude-sandbox-statusline"}}`}
		if a.yolo {
			r.Cmd = append(r.Cmd, "--dangerously-skip-permissions")
		}
		r.Cmd = append(r.Cmd, addDirs...)
		r.Cmd = append(r.Cmd, c.AppArgs...)
	}
	r.Workdir = projectRoot + "/" + a.workdirName
	r.Name = a.workdirName
	return nil
}

// oneWord replaces every whitespace character with _.
func oneWord(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\n\v\f\r", r) {
			return '_'
		}
		return r
	}, s)
}

// protectGit: a mounted repo is read-write except for .git/config and .git/hooks. Both can name
// commands, host git runs them — the launcher's own --pull and --list-instances, your push after
// review — and neither shows up in the diff you review. A file bind mount cannot be renamed over,
// so `git config` writes (git remote add, push -u) fail in here; do those on the host.
func protectGit(r *launcher.Run, src, dst string) error {
	if fi, err := os.Stat(src + "/.git"); err != nil || !fi.IsDir() {
		return nil
	}
	if fi, err := os.Stat(src + "/.git/config"); err == nil && fi.Mode().IsRegular() {
		r.Mount(src + "/.git/config:" + dst + "/.git/config:ro")
	}
	// Create it first: an absent hooks dir would be the sandbox's to create.
	if err := os.MkdirAll(src+"/.git/hooks", 0o777); err != nil {
		return err
	}
	r.Mount(src + "/.git/hooks:" + dst + "/.git/hooks:ro")
	return nil
}

// splitMountSpec splits DIR[:NAME] on the LAST colon, so absolute paths with no name still work.
func splitMountSpec(spec string) (path, name string) {
	i := strings.LastIndex(spec, ":")
	if i < 0 {
		return spec, ""
	}
	p, n := spec[:i], spec[i+1:]
	if p != "" && n != "" && !strings.Contains(n, "/") {
		return p, n
	}
	return spec, ""
}

// mountProjects mounts the project — the instance, or $PWD — and every -m directory, and returns
// the project's host path and claude's --add-dir arguments.
func (a *App) mountProjects(r *launcher.Run) (projectSrc string, addDirs []string, err error) {
	if a.instanceID != "" {
		// The clone is the project: $PWD is not mounted at all, so nothing outside the instance
		// is reachable, and /projects/<id> is both the working directory and the session-history
		// key.
		if projectSrc, err = launcher.Canonical(a.instanceDir); err != nil {
			return "", nil, err
		}
		a.workdirName = a.instanceID
	} else {
		wd, err := os.Getwd()
		if err == nil {
			wd, err = filepath.EvalSymlinks(wd)
		}
		if err != nil {
			return "", nil, err
		}
		projectSrc = wd
		if a.workdirName == "" {
			a.workdirName = filepath.Base(wd)
		}
		a.workdirName = ids.Sanitize(a.workdirName)
	}
	used := map[string]string{a.workdirName: projectSrc}
	r.Mount(projectSrc + ":" + projectRoot + "/" + a.workdirName)
	if err := protectGit(r, projectSrc, projectRoot+"/"+a.workdirName); err != nil {
		return "", nil, err
	}

	for _, spec := range a.extraMounts {
		path, name := splitMountSpec(spec)
		path = launcher.ExpandTilde(path)
		if _, err := os.Stat(path); err != nil {
			return "", nil, fmt.Errorf("mount source does not exist: %s", path)
		}
		if path, err = launcher.Canonical(path); err != nil {
			return "", nil, err
		}
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			return "", nil, fmt.Errorf("mount source is not a directory: %s", path)
		}
		if name == "" {
			name = filepath.Base(path)
		}
		name = ids.Sanitize(name)
		if prev, ok := used[name]; ok {
			return "", nil, fmt.Errorf("mount name '%s' is already used by %s — disambiguate with -m %s:OTHERNAME", name, prev, path)
		}
		used[name] = path
		r.Mount(path + ":" + projectRoot + "/" + name)
		if err := protectGit(r, path, projectRoot+"/"+name); err != nil {
			return "", nil, err
		}
		addDirs = append(addDirs, "--add-dir", projectRoot+"/"+name)
	}
	return projectSrc, addDirs, nil
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func (a *App) hostConveniences(r *launcher.Run, projectSrc string) {
	h := os.Getenv("HOME")
	if isFile(h + "/.gitconfig") {
		r.Mount(h + "/.gitconfig:" + home + "/.gitconfig:ro")
	}
	if exists("/etc/localtime") {
		r.Mount("/etc/localtime:/etc/localtime:ro")
	}
	// The image has no ~/.ssh, so under --git an SSH git operation would fail host-key
	// verification even with the agent socket forwarded. known_hosts is the one piece of ~/.ssh
	// that is both safe to share and actually required. ~/.ssh/config is deliberately NOT
	// mounted: it names key files, agents and ProxyJump hosts that do not exist in here — which
	// is also why cloning happens on the host. For a host you have never connected to, add
	//   -e GIT_SSH_COMMAND='ssh -o StrictHostKeyChecking=accept-new'
	if isFile(h + "/.ssh/known_hosts") {
		r.Mount(h + "/.ssh/known_hosts:" + home + "/.ssh/known_hosts:ro")
	}

	// A [user] block reached through `includeIf "gitdir:..."` cannot match inside the container,
	// where repos live under /projects. Resolve the identity the host would actually use for the
	// directory we are about to mount as the project and forward it instead. Override with
	// -e GIT_AUTHOR_NAME=... — the launcher's own values are emitted first precisely so that
	// yours win.
	name, _ := gitOut("-C", projectSrc, "config", "--get", "user.name")
	email, _ := gitOut("-C", projectSrc, "config", "--get", "user.email")
	if name != "" {
		r.Env("GIT_AUTHOR_NAME=" + name)
		r.Env("GIT_COMMITTER_NAME=" + name)
	}
	if email != "" {
		r.Env("GIT_AUTHOR_EMAIL=" + email)
		r.Env("GIT_COMMITTER_EMAIL=" + email)
	}
	// An instance lives outside every path an includeIf "gitdir:" block knows about, so an
	// identity that only exists in such a block silently disappears here — and only shows up as
	// a failed commit twenty minutes later.
	if a.instanceID != "" && (name == "" || email == "") {
		msg.Warn("no git identity resolves for %s — commits in this sandbox will fail.", projectSrc)
		msg.Warn("key it off the remote instead of the path, e.g.")
		msg.Warn(`  [includeIf "hasconfig:remote.*.url:git@github.com:acme/**"] path = ~/.gitconfig-acme`)
		msg.Warn("or pass -e GIT_AUTHOR_NAME=... -e GIT_AUTHOR_EMAIL=...")
	}
}

func isSocket(p string) bool {
	fi, err := os.Stat(p)
	return p != "" && err == nil && fi.Mode()&os.ModeSocket != 0
}

var netrcEntry = regexp.MustCompile(`(?m)(^|\s)(machine|default)(\s|$)`)

// checkNetrc refuses a file that is not a netrc, or that others can read.
func checkNetrc(flag, path string) (string, error) {
	if !isFile(path) {
		return "", fmt.Errorf("%s: %s is not a regular file", flag, path)
	}
	path, err := launcher.Canonical(path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil || !netrcEntry.Match(data) {
		return "", fmt.Errorf("%s: %s has no 'machine' or 'default' entry, so it is not a netrc", flag, path)
	}
	// It carries a bearer token in cleartext. curl and ftp refuse a netrc that anyone else can
	// read; match them.
	if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s: %s is mode %o and holds a token — chmod 600 it", flag, path, fi.Mode().Perm())
	}
	return path, nil
}

// credentials decides what reaches remotes. Nothing in the container can authenticate against a
// remote on its own: ~/.git-credentials and ~/.config/gh are not mounted, so the `store` and `gh`
// credential helpers a mounted ~/.gitconfig names find nothing to hand over. Whatever this
// forwards is therefore the whole of it — which is what makes withholding a real boundary and not
// a nudge, unlike a pre-push hook or a pushurl, which anything with a shell can undo, or a deny
// rule in ~/.claude/settings.json, which is on a read-write mount.
//
// Default to forwarding nothing: read the diff on the host and push from there. Instances make
// that painless — they are cloned and --pull'ed by host git, so nothing in the normal flow needs
// a credential inside the container.
//
// The two ways to lift that are not the same size:
//
//	--git     forwards the ssh agent, and is all-or-nothing for the key it holds: the agent signs
//	          the handshake and never learns which git command follows, so "fetch but not push"
//	          does not exist here.
//	--git-ro  forwards a netrc instead. The split it buys is real but it is not this launcher's
//	          doing — it is the token's scope, enforced by the forge. We only decide which
//	          credential goes in.
//
// --git is a superset: it forwards the netrc too, when there is one, so that https remotes and
// Go/uv dependencies reach the same repos ssh does. Asking for both is still refused — --git-ro is
// a claim that the sandbox cannot push, and --git makes it false, so the pair is much more likely
// a mistake than a plan.
func (a *App) credentials(r *launcher.Run, projectSrc string) (netrcPath string, agentForwarded bool, err error) {
	if a.forwardAgent && a.useNetrc {
		return "", false, errors.New("--git and --git-ro contradict each other: --git forwards an agent that can push, and the netrc with it. Pick one.")
	}
	sock := os.Getenv("SSH_AUTH_SOCK")
	if a.forwardAgent {
		if isSocket(sock) {
			r.Mount(sock + ":/ssh-agent")
			r.Env("SSH_AUTH_SOCK=/ssh-agent")
			agentForwarded = true
		} else {
			msg.Warn("--git given but $SSH_AUTH_SOCK is not a live socket on the host — ssh remotes stay unreachable")
		}
	} else {
		// Without a credential, an https remote would otherwise sit on a username prompt until it
		// is noticed. Fail it instead. This holds under --git-ro too: a host the netrc says
		// nothing about should fail, not wait.
		r.Env("GIT_TERMINAL_PROMPT=0")
	}

	// --git-ro insists on a netrc; --git takes the default one if it is there and carries on
	// without it if not.
	flag := ""
	if a.useNetrc {
		flag = "--git-ro"
		netrcPath = launcher.ExpandTilde(orDefault(a.netrcSrc, a.netrcFile))
		if !exists(netrcPath) {
			return "", false, fmt.Errorf(`--git-ro: no netrc at %s. Create it with a token you scoped to reads on the forge:
    machine github.com login x-access-token password <read-only token>
  then chmod 600 it. Elsewhere is fine too: --git-ro=FILE, or $CLAUDE_SANDBOX_NETRC.`, netrcPath)
		}
	} else if def := launcher.ExpandTilde(a.netrcFile); a.forwardAgent && exists(def) {
		flag = "--git"
		netrcPath = def
	}

	if netrcPath != "" {
		if netrcPath, err = checkNetrc(flag, netrcPath); err != nil {
			return "", false, err
		}
		r.Mount(netrcPath + ":" + home + "/.netrc:ro")

		// Go reads that file by itself: GOAUTH defaults to netrc. git does not, and is pointed at
		// it by credential.helper=netrc-ro in the image's /etc/gitconfig — see
		// apps/claude-code/helpers/netrc-ro.
		//
		// What Go does *not* get for free is which module paths are private. That lives in the
		// host's go env file, which is not among the things mounted, so in here it reads empty
		// and a private path is looked up on proxy.golang.org — which 404s, having first been
		// told the path. Resolve it on the host and forward it, the same way the git identity is.
		if _, err := exec.LookPath("go"); err == nil {
			out, _ := exec.Command("go", "env", "GOPRIVATE", "GONOPROXY", "GONOSUMDB").Output()
			vals := append(strings.Split(string(out), "\n"), "", "", "")
			set := false
			for i, k := range []string{"GOPRIVATE", "GONOPROXY", "GONOSUMDB"} {
				if vals[i] != "" {
					r.Env(k + "=" + vals[i])
					set = true
				}
			}
			if !set && exists(projectSrc+"/go.mod") {
				msg.Warn("%s: this is a Go module but GOPRIVATE is unset on the host, so a", flag)
				msg.Warn("  private dependency will be looked up on proxy.golang.org and fail. Fix it")
				msg.Warn("  once with: go env -w GOPRIVATE='github.com/acme/*'  (or pass -e GOPRIVATE=...)")
			}
		}
		if a.useNetrc {
			msg.Info("--git-ro: forwarding %s — the sandbox gets exactly what that token is scoped for", netrcPath)
		} else {
			msg.Info("--git: forwarding %s alongside the ssh agent", netrcPath)
		}
	} else if !a.forwardAgent && isSocket(sock) {
		msg.Info("ssh agent withheld: fetch and push are unavailable in here (--git forwards it, --git-ro forwards a read-only token)")
	}
	return netrcPath, agentForwarded, nil
}
