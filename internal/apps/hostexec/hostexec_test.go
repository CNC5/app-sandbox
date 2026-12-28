package hostexec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"app-sandbox/internal/launcher"
)

func parse(args ...string) (*App, *launcher.Core, error) {
	a := &App{}
	c := &launcher.Core{}
	for len(args) > 0 {
		n, err := a.ParseArg(c, args)
		if err != nil {
			return a, c, err
		}
		args = args[n:]
	}
	return a, c, nil
}

func TestParseArg(t *testing.T) {
	a, c, err := parse("-m", "x", "--ro=/r", "--gpu", "--no-pwd", "ls", "-la", "--ro", "-m")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.AppArgs, []string{"ls", "-la", "--ro", "-m"}) {
		t.Errorf("program args = %q, want the program's flags untouched", c.AppArgs)
	}
	if !slices.Equal(a.extraMounts, []string{"x"}) || !slices.Equal(a.ro, []string{"/r"}) || !a.desktop.GPU || !a.noPWD {
		t.Errorf("options = %+v", a)
	}
	if _, _, err := parse("--bogus", "ls"); err == nil {
		t.Error("an unknown option before the program was accepted")
	}
}

// fakeRoot builds a host root with /usr, the usr links given, and /etc/ssl.
func fakeRoot(t *testing.T, links map[string]string) string {
	root := t.TempDir()
	for _, d := range []string{"usr/bin", "usr/sbin", "usr/lib", "usr/lib64", "usr/lib32", "etc/ssl"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for l, target := range links {
		if target == "" {
			os.Mkdir(filepath.Join(root, l), 0o755)
		} else if err := os.Symlink(target, filepath.Join(root, l)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func merged() map[string]string {
	return map[string]string{"bin": "usr/bin", "sbin": "usr/sbin", "lib": "usr/lib", "lib64": "usr/lib64"}
}

func TestSystemMountsMerged(t *testing.T) {
	links := merged()
	links["lib32"] = "usr/lib32"
	root := fakeRoot(t, links)
	got, err := (&App{root: root}).systemMounts()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{root + "/usr:/usr:ro", root + "/usr/lib32:/lib32:ro", root + "/etc/ssl:/etc/ssl:ro"}
	if !slices.Equal(got, want) {
		t.Errorf("mounts = %q, want %q", got, want)
	}
}

func TestSystemMountsSplitUsr(t *testing.T) {
	for _, l := range []string{"lib64", "sbin"} {
		links := merged()
		links[l] = "" // a real directory
		if _, err := (&App{root: fakeRoot(t, links)}).systemMounts(); err == nil || !strings.Contains(err.Error(), "merged-usr") {
			t.Errorf("split-usr /%s: err = %v", l, err)
		}
	}
	links := merged()
	links["lib"] = "usr/lib64" // a symlink, but not to its /usr namesake
	if _, err := (&App{root: fakeRoot(t, links)}).systemMounts(); err == nil {
		t.Error("/lib -> usr/lib64 was accepted")
	}
}

func TestContainerPath(t *testing.T) {
	extra := t.TempDir()
	got := containerPath("/usr/bin:relative:/nonexistent-dir:"+extra+":/bin", []string{extra})
	if want := "/usr/bin:" + extra + ":/bin"; got != want {
		t.Errorf("containerPath = %q, want %q", got, want)
	}
	if got := containerPath("relative", nil); got != "/usr/local/bin:/usr/bin:/bin" {
		t.Errorf("containerPath with nothing left = %q", got)
	}
}

func executable(t *testing.T, dir, name string) string {
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveProg(t *testing.T) {
	bin, project := t.TempDir(), t.TempDir()
	p := executable(t, bin, "tool")
	executable(t, project, "build.sh")
	t.Setenv("PATH", bin+":/usr/bin")

	prog, mount, err := resolveProg("tool", "", "/projects/x", nil)
	if err != nil || prog != p || mount != p+":"+p+":ro" {
		t.Errorf("outside every mount: %q %q %v", prog, mount, err)
	}
	if prog, mount, _ = resolveProg("tool", "", "/projects/x", []string{bin}); prog != p || mount != "" {
		t.Errorf("under --ro: %q %q", prog, mount)
	}
	if prog, mount, _ = resolveProg(filepath.Join(project, "build.sh"), project, "/projects/x", nil); prog != "/projects/x/build.sh" || mount != "" {
		t.Errorf("in the project: %q %q", prog, mount)
	}
	if prog, mount, _ = resolveProg("sh", "", "/projects/x", nil); !strings.HasPrefix(prog, "/usr/") || mount != "" {
		t.Errorf("in /usr: %q %q", prog, mount)
	}
	if _, _, err := resolveProg("no-such-program-anywhere", "", "/projects/x", nil); err == nil {
		t.Error("a missing program resolved")
	}
}

func TestRoMounts(t *testing.T) {
	dir := t.TempDir()
	if got, err := roMounts([]string{dir, "/usr/share"}); err != nil || !slices.Equal(got, []string{dir}) {
		t.Errorf("roMounts = %q %v, want the dir alone (/usr is mounted already)", got, err)
	}
	for _, bad := range []string{"/", "/proc", "/dev", filepath.Join(dir, "missing")} {
		if _, err := roMounts([]string{bad}); err == nil {
			t.Errorf("--ro %s was accepted", bad)
		}
	}
}

func TestPrepare(t *testing.T) {
	bin := t.TempDir()
	p := executable(t, bin, "tool")
	t.Setenv("PATH", bin+":/usr/bin")
	a, c, err := parse("--no-pwd", "tool", "-x")
	if err != nil {
		t.Fatal(err)
	}
	a.root = fakeRoot(t, merged())
	c.HostUID, c.HostGID = 1000, 1000
	r := &launcher.Run{}
	if err := a.Prepare(c, r); err != nil {
		t.Fatal(err)
	}
	if want := []string{initPath, "--", p, "-x"}; !slices.Equal(r.Cmd, want) {
		t.Errorf("Cmd = %q, want %q", r.Cmd, want)
	}
	if !r.NoInit || r.Workdir != home || r.Name != "tool" {
		t.Errorf("NoInit %v, Workdir %q, Name %q", r.NoInit, r.Workdir, r.Name)
	}
	for _, m := range []string{a.root + "/usr:/usr:ro", p + ":" + p + ":ro"} {
		if !slices.Contains(r.Mounts, m) {
			t.Errorf("mounts %q lack %s", r.Mounts, m)
		}
	}
	// The runtime dir is the core's: a second tmpfs there would be a duplicate mount point.
	if slices.ContainsFunc(r.Security, func(f string) bool { return strings.HasPrefix(f, launcher.RuntimeDir(c)+":") }) {
		t.Errorf("security %q mounts the runtime dir", r.Security)
	}
	// The program's own directory is not mounted, so it is not on PATH; it runs by its path.
	if !slices.Contains(r.AutoEnv, "PATH=/usr/bin") {
		t.Errorf("env %q lacks the filtered PATH", r.AutoEnv)
	}
}
