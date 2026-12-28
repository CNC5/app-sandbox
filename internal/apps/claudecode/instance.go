package claudecode

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"app-sandbox/internal/ids"
	"app-sandbox/internal/launcher"
	"app-sandbox/internal/msg"
)

// A repo instance is a persistent host directory holding a clone, bind-mounted at /projects/<id>.
// It replaces the $PWD mount entirely: the clone *is* the project. The id is the session-history
// key, so it is derived from the repo name and not from a hash — you have to be able to predict it.

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (a *App) instanceExists(c *launcher.Core, id string) bool {
	return id != "" && exists(filepath.Join(a.root(c), id, ".git"))
}

// hgit is host git over a tree the sandbox has written to. Hooks and fsmonitor are both commands,
// so neither is honoured here. The read-only .git/config and .git/hooks mounts already keep the
// sandbox from setting them; this covers trees it wrote to before those existed.
func hgit(args ...string) *exec.Cmd {
	return exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
}

// gitOut is $(hgit ... 2>/dev/null).
func gitOut(args ...string) (string, error) {
	out, err := hgit(args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

// gitOutLoud is $(hgit ...): stderr reaches the user.
func gitOutLoud(args ...string) (string, error) {
	c := hgit(args...)
	c.Stderr = os.Stderr
	out, err := c.Output()
	return strings.TrimRight(string(out), "\n"), err
}

// gitRun runs host git with the terminal attached.
func gitRun(args ...string) error {
	c := hgit(args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Validate refuses inconsistent instance options before anything touches docker. All of this is
// cheap and network-free, so a typo fails instantly.
func (a *App) Validate(c *launcher.Core) error {
	if a.doList {
		a.listInstances(c)
		return launcher.ErrDone
	}
	if a.rmInstance != "" {
		if err := a.removeInstance(c, a.rmInstance); err != nil {
			return err
		}
		return launcher.ErrDone
	}
	if a.containers {
		for _, id := range []int{c.HostUID, c.HostGID} {
			if id >= subIDStart && id < subIDStart+subIDCount {
				return fmt.Errorf("--containers: your id %d is inside the image's subordinate id range %d-%d, which the kernel refuses to map", id, subIDStart, subIDStart+subIDCount-1)
			}
		}
	}
	if a.repoURL != "" || a.instanceID != "" {
		if a.workdirName != "" {
			return fmt.Errorf("-w/--workdir names the $PWD mount, which a repo instance replaces; use '%s <url> <id>' or -i ID", msg.Prog)
		}
		if a.instanceID == "" {
			// Sanitize's generic 'project' fallback is wrong here: it would silently pool
			// unrelated repos into one instance.
			raw := repoNameFromURL(a.repoURL)
			if !regexp.MustCompile(`[A-Za-z0-9]`).MatchString(raw) {
				return fmt.Errorf("cannot derive an instance name from '%s' — give one: %s <url> <id>", a.repoURL, msg.Prog)
			}
			a.instanceID = ids.Sanitize(raw)
			if !ids.IsPlausibleID(a.instanceID) {
				return fmt.Errorf("derived instance name '%s' is not usable — give one: %s <url> <id>", a.instanceID, msg.Prog)
			}
		}
		a.instanceDir = filepath.Join(a.root(c), a.instanceID)
		if a.repoURL == "" && !a.instanceExists(c, a.instanceID) {
			return fmt.Errorf("no instance '%s' in %s — see '%s --list-instances', or give a repo URL to create it", a.instanceID, a.root(c), msg.Prog)
		}
		return nil
	}
	switch {
	case a.doPull:
		return fmt.Errorf("--pull only applies to a repo instance")
	case a.repoBranch != "":
		return fmt.Errorf("--branch only applies to a repo instance")
	case a.force:
		return fmt.Errorf("--force only applies to --rm-instance")
	}
	return nil
}

// listInstances: instances are just clones in a directory, so listing is a glob that skips the
// .tmp-* and .locks entries alongside them.
func (a *App) listInstances(c *launcher.Core) {
	root := a.root(c)
	msg.Info("instances in %s", root)
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		dir := filepath.Join(root, e.Name())
		if strings.HasPrefix(e.Name(), ".") || !exists(filepath.Join(dir, ".git")) {
			continue
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			continue
		}
		origin, err := gitOut("-C", dir, "remote", "get-url", "origin")
		if err != nil {
			origin = "-"
		}
		branch, err := gitOut("-C", dir, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil {
			branch = "detached"
		}
		dirty := ""
		if st, _ := gitOut("-C", dir, "status", "--porcelain"); st != "" {
			dirty = " *"
		}
		fmt.Printf("%-24s %-18s %s%s\n", e.Name(), branch, origin, dirty)
	}
}

// removeInstance throws away a work tree that lives nowhere else, so the bar is: nothing
// uncommitted, nothing unpushed. --force is the escape hatch.
func (a *App) removeInstance(c *launcher.Core, id string) error {
	if !ids.IsPlausibleID(id) {
		return fmt.Errorf("not a usable instance id: %s", id)
	}
	root := a.root(c)
	dir := filepath.Join(root, id)
	if !exists(filepath.Join(dir, ".git")) {
		return fmt.Errorf("no instance '%s' in %s", id, root)
	}
	if !a.force {
		if st, _ := gitOutLoud("-C", dir, "status", "--porcelain"); st != "" {
			return fmt.Errorf("instance '%s' has uncommitted or untracked files — look at %s, or use --force", id, dir)
		}
		if unpushed, _ := gitOut("-C", dir, "log", "--branches", "--not", "--remotes", "--format=%h", "-1"); unpushed != "" {
			return fmt.Errorf("instance '%s' has commits that are on no remote — push them, or use --force", id)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	os.Remove(filepath.Join(root, ".locks", id+".lock"))
	msg.Info("removed %s", dir)
	// Session history is keyed by container path and is not ours to delete.
	msg.Info("session history for %s/%s remains in each profile's .claude/projects/-projects-%s under %s", projectRoot, id, id, c.Profiles.Root)
	return nil
}

// pullInstance is the only thing allowed to change an existing tree, so it is timid on purpose:
// fast-forward or nothing, never on top of work in progress. When it refuses, the fix is an
// ordinary git command in --shell.
func (a *App) pullInstance(dir string) error {
	id := a.instanceID
	if hgit("-C", dir, "rev-parse", "--is-inside-work-tree").Run() != nil {
		return fmt.Errorf("--pull: %s is not a git work tree", dir)
	}
	gitDir, err := gitOutLoud("-C", dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return launcher.ExitError{Code: 1}
	}
	for _, state := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"} {
		if _, err := os.Lstat(filepath.Join(gitDir, state)); err == nil {
			return fmt.Errorf("--pull: instance '%s' has an unfinished operation (%s) — sort it out in --shell first", id, state)
		}
	}
	branch, err := gitOutLoud("-C", dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return fmt.Errorf("--pull: instance '%s' is on a detached HEAD", id)
	}
	// Untracked files deliberately do not block a fast-forward: git already refuses one that
	// would clobber an untracked file, with a better message.
	if st, _ := gitOutLoud("-C", dir, "status", "--porcelain", "--untracked-files=no"); st != "" {
		return fmt.Errorf("--pull: instance '%s' has uncommitted changes — commit or stash them first", id)
	}
	remote, err := gitOut("-C", dir, "config", "--get", "branch."+branch+".remote")
	if err != nil {
		remote = "origin"
	}
	msg.Info("fetching %s in %s", remote, dir)
	if gitRun("-C", dir, "fetch", "--prune", "--tags", remote) != nil {
		return fmt.Errorf("--pull: fetch from %s failed", remote)
	}
	upstream, err := gitOutLoud("-C", dir, "rev-parse", "--symbolic-full-name", "--verify", "--quiet", "@{upstream}")
	if err != nil {
		return fmt.Errorf("--pull: branch '%s' has no upstream to fast-forward from", branch)
	}
	counts, err := gitOutLoud("-C", dir, "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
	f := strings.Fields(counts)
	if err != nil || len(f) != 2 {
		return launcher.ExitError{Code: 1}
	}
	ahead, behind := f[0], f[1]
	switch {
	case behind == "0":
		msg.Info("%s is already up to date", branch)
	case ahead != "0":
		return fmt.Errorf("--pull: '%s' has diverged from %s (%s local, %s remote) — merge or rebase it yourself", branch, strings.TrimPrefix(upstream, "refs/remotes/"), ahead, behind)
	default:
		if gitRun("-C", dir, "merge", "--ff-only", "@{upstream}") != nil {
			return fmt.Errorf("--pull: fast-forward failed")
		}
	}
	return nil
}

// setupInstance clones or reuses the instance. The clone runs on the HOST, with host git. It has
// to: SSH host aliases from ~/.ssh/config, known_hosts and credential helpers all live there and
// none of them exist inside the image. It also means --net none still gets you a populated tree.
// It runs after the build so '--build --no-run' never touches the network.
func (a *App) setupInstance(c *launcher.Core, r *launcher.Run) error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git not found in PATH — instances are cloned on the host so they can use your ssh config and credential helpers")
	}
	root := a.root(c)
	if err := os.MkdirAll(root, 0o777); err != nil {
		return err
	}

	// Serialise setup only. Two sessions sharing one tree afterwards is allowed (and useful, e.g.
	// one --shell alongside claude); it is the clone that must not race. Locks live in their own
	// subdirectory, never inside the instance: a lock file has to outlive the run that took it
	// (deleting one you hold is a race), so keeping them out of the root leaves it holding only
	// instances.
	if err := os.MkdirAll(filepath.Join(root, ".locks"), 0o777); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(root, ".locks", a.instanceID+".lock"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}

	dir := a.instanceDir
	if !exists(filepath.Join(dir, ".git")) {
		if a.repoURL == "" {
			return fmt.Errorf("no instance '%s' and no repo URL to create it from", a.instanceID)
		}
		if _, err := os.Lstat(dir); err == nil {
			return fmt.Errorf("%s exists but is not a git clone — remove it or choose another id", dir)
		}
		msg.Info("cloning %s into %s", a.repoURL, dir)
		// Clone into a sibling temp dir and rename it into place, so an interrupted clone can
		// never leave a half-populated tree that the next run reuses as if it were finished.
		tmp, err := os.MkdirTemp(root, ".tmp-"+a.instanceID+".")
		if err != nil {
			return err
		}
		removeTmp := r.OnExit(func() { os.RemoveAll(tmp) })
		args := []string{"clone"}
		if a.repoBranch != "" {
			args = append(args, "--branch", a.repoBranch)
		}
		clone := exec.Command("git", append(args, "--", a.repoURL, filepath.Join(tmp, "repo"))...)
		clone.Stdin, clone.Stdout, clone.Stderr = os.Stdin, os.Stdout, os.Stderr
		if clone.Run() != nil {
			return fmt.Errorf("clone failed: %s", a.repoURL)
		}
		if err := os.Rename(filepath.Join(tmp, "repo"), dir); err != nil {
			return err
		}
		removeTmp()
	} else {
		// Existing instance: the tree is reused exactly as it is. That is the whole point of an
		// instance — work in progress survives. Only --pull may touch it.
		origin, _ := gitOut("-C", dir, "remote", "get-url", "origin")
		if a.repoURL != "" && origin != "" {
			if repoKey(a.repoURL) != repoKey(origin) {
				return fmt.Errorf("instance '%s' is a clone of %s, not %s — give it its own id: %s <url> <id>", a.instanceID, origin, a.repoURL, msg.Prog)
			} else if a.repoURL != origin {
				msg.Warn("instance '%s' has origin %s; reusing it for %s", a.instanceID, origin, a.repoURL)
			}
		}
		if a.repoBranch != "" {
			cur, _ := gitOut("-C", dir, "symbolic-ref", "--quiet", "--short", "HEAD")
			if cur != a.repoBranch {
				return fmt.Errorf("--branch applies to the initial clone only; instance '%s' is on %s", a.instanceID, orDefault(cur, "a detached HEAD"))
			}
		}
		if a.doPull {
			if err := a.pullInstance(dir); err != nil {
				return err
			}
		}
		branch, err := gitOut("-C", dir, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil {
			branch = "detached HEAD"
		}
		msg.Info("reusing instance %s (%s, %s)", a.instanceID, branch, dir)
	}
	lock.Close()

	// $PWD is invisible in this mode, so say so once rather than let someone wonder why claude
	// cannot see the directory they launched from.
	msg.Info("working in %s/%s ($PWD is not mounted)", projectRoot, a.instanceID)

	if running := c.Docker.Running("name=^sandbox-" + c.App + "-" + regexp.QuoteMeta(a.instanceID) + "-[0-9]+$"); running != "" {
		msg.Warn("instance '%s' is already open in %s", a.instanceID, running)
	}
	return nil
}
