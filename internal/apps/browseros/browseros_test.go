package browseros

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"app-sandbox/internal/launcher"
)

// prepare parses args and runs Prepare in a fake host: a project dir as $PWD, an empty home and a
// Wayland socket.
func prepare(t *testing.T, args ...string) *launcher.Run {
	t.Helper()
	tmp := t.TempDir()
	project, run := filepath.Join(tmp, "proj"), filepath.Join(tmp, "run")
	for _, d := range []string{project, run, filepath.Join(tmp, "home")} {
		os.Mkdir(d, 0o700)
	}
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("SSH_AUTH_SOCK", "")
	l, err := net.Listen("unix", filepath.Join(run, "wayland-0"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	t.Chdir(project)

	a := New().(*App)
	c := launcher.NewCore("browseros", tmp)
	o := &launcher.Options{}
	if err := c.Parse(a, o, launcher.NewFlagSet(a, o), args); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(tmp, "seccomp.json"), []byte("{}"), 0o600)
	r := &launcher.Run{}
	if err := a.Prepare(c, r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCommand(t *testing.T) {
	r := prepare(t, "-p", "open example.com")
	if len(r.Cmd) < 4 || r.Cmd[0] != "with-browseros" || r.Cmd[1] != "claude" || r.Cmd[2] != "--mcp-config" || !strings.Contains(r.Cmd[3], "127.0.0.1:9200/mcp") {
		t.Fatalf("Cmd = %q, want with-browseros claude --mcp-config ...", r.Cmd)
	}
	if !slices.Equal(r.Cmd[len(r.Cmd)-2:], []string{"-p", "open example.com"}) {
		t.Errorf("Cmd = %q, claude's arguments are not last", r.Cmd)
	}
	if slices.ContainsFunc(r.AutoEnv, func(e string) bool { return strings.HasPrefix(e, "BROWSEROS_LOG=") }) {
		t.Errorf("env %q logs without --browser-log", r.AutoEnv)
	}
	if !slices.Contains(r.AutoEnv, "CLAW_ANALYTICS_ENABLED=false") {
		t.Errorf("env %q leaves telemetry on", r.AutoEnv)
	}
}

func TestShell(t *testing.T) {
	r := prepare(t, "--shell")
	if want := []string{"with-browseros", "bash", "-l"}; !slices.Equal(r.Cmd, want) {
		t.Errorf("Cmd = %q, want %q", r.Cmd, want)
	}
}

func TestBrowserLog(t *testing.T) {
	r := prepare(t, "--browser-log")
	if !slices.Contains(r.AutoEnv, "BROWSEROS_LOG="+r.Workdir+"/.browseros.log") {
		t.Errorf("env %q, want the log in the project %s", r.AutoEnv, r.Workdir)
	}
	log := filepath.Join(t.TempDir(), "b.log")
	r = prepare(t, "--browser-log="+log, "-c")
	if !slices.Contains(r.AutoEnv, "BROWSEROS_LOG="+containerLog) || !slices.Contains(r.Mounts, log+":"+containerLog) {
		t.Errorf("env %q mounts %q, want the host file mounted", r.AutoEnv, r.Mounts)
	}
	if r.Cmd[len(r.Cmd)-1] != "-c" {
		t.Errorf("Cmd = %q: -c was taken as the log file", r.Cmd)
	}
}
