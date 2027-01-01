package claudecode

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"app-sandbox/internal/launcher"
)

func TestIsGitURL(t *testing.T) {
	bare := filepath.Join(t.TempDir(), "r.git")
	os.Mkdir(bare, 0o700)
	for in, want := range map[string]bool{
		"git@github.com:me/app.git":         true,
		"git@github.com:app.git":            true,
		"github.com:me/app":                 true,
		"localhost:repo.git":                true,
		"https://github.com/me/app":         true,
		"https://github.com/me/app.git":     true,
		"ssh://git@host.example:22/o/r":     true,
		"git+ssh://host.example/o/r":        true,
		"file:///srv/repo":                  true,
		"file://x":                          true,
		bare:                                true,
		"https://example.com":               false,
		"https://example.com/":              false,
		"https://example.com/a/b is down":   false,
		"TODO:fixme":                        false,
		"note.txt:42":                       false,
		`C:\src`:                            false,
		"github.com:me":                     false,
		"host.example:/abs":                 false,
		"--model":                           false,
		"opus":                              false,
		"explain this repo":                 false,
		"missing.git":                       false,
		"":                                  false,
		"git@github.com:me/app\x01":         false,
		filepath.Join(t.TempDir(), "x.git"): false,
	} {
		if got := isGitURL(in); got != want {
			t.Errorf("isGitURL(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestRepoName(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:me/app.git":       "app",
		"https://github.com/me/app/":      "app",
		"https://github.com/me/app.git#x": "app",
		"https://h/me/app?ref=1":          "app",
		"git@h:repo":                      "repo",
		"https://h/":                      "h",
	} {
		if got := repoNameFromURL(in); got != want {
			t.Errorf("repoNameFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRepoKey(t *testing.T) {
	same := []string{
		"git@github.com:Me/App.git",
		"https://github.com/me/app",
		"ssh://git@github.com:22/me/app.git",
		"https://github.com/me/app/",
	}
	for _, u := range same {
		if k := repoKey(u); k != "github.com/me/app" {
			t.Errorf("repoKey(%q) = %q", u, k)
		}
	}
	if repoKey("git@github.com:me/app.git") == repoKey("git@github.com:you/app.git") {
		t.Error("different owners compare equal")
	}
}

func TestParseSSHG(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "id_ed25519")
	os.WriteFile(key, nil, 0o600)
	s := parseSSHG("h", "user git\nhostname h.example\nport 2222\nidentityfile "+key+"\nidentityfile "+dir+"/missing\nidentityfile "+key+"\nproxyjump none\n")
	if s.hostName != "h.example" || s.user != "git" || s.port != "2222" || !slices.Equal(s.identities, []string{key}) {
		t.Errorf("parseSSHG = %+v", s)
	}
	if s.jumps != nil {
		t.Errorf("proxyjump none: jumps = %q", s.jumps)
	}
	if j := parseSSHG("h", "hostname h.example\nproxyjump alice@bastion:2222,b2\n").jumps; !slices.Equal(j, []string{"alice@bastion:2222", "b2"}) {
		t.Errorf("jumps = %q", j)
	}
	for e, want := range map[string]string{"bastion": "bastion", "alice@b.example:2222": "b.example", "[::1]:22": "", "b;x": ""} {
		if m := jumpEntry.FindStringSubmatch(e); (m == nil && want != "") || (m != nil && m[1] != want) {
			t.Errorf("jumpEntry(%q) = %q, want host %q", e, m, want)
		}
	}
}

func TestCheckNetrc(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "netrc")
	os.WriteFile(good, []byte("machine github.com login x password y\n"), 0o600)
	if p, err := checkNetrc("--git-ro", good); err != nil || p != good {
		t.Errorf("good netrc: %q %v", p, err)
	}
	open := filepath.Join(dir, "open")
	os.WriteFile(open, []byte("default login x password y"), 0o644)
	if _, err := checkNetrc("--git-ro", open); err == nil || !strings.Contains(err.Error(), "is mode 644") {
		t.Errorf("world-readable netrc: %v", err)
	}
	junk := filepath.Join(dir, "junk")
	os.WriteFile(junk, []byte("machinery\n"), 0o600)
	if _, err := checkNetrc("--git-ro", junk); err == nil || !strings.Contains(err.Error(), "not a netrc") {
		t.Errorf("junk netrc: %v", err)
	}
	if _, err := checkNetrc("--git-ro", dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("directory netrc: %v", err)
	}
}

func TestPositionalArgs(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "fix-42", ".git"), 0o700)
	t.Setenv("APP_SANDBOX_INSTANCE_ROOT", root)
	parse := func(args ...string) (*App, []string) {
		a := New().(*App)
		c := launcher.NewCore("claude-code", "")
		o := &launcher.Options{}
		if err := c.Parse(a, o, launcher.NewFlagSet(a, o), args); err != nil {
			t.Fatal(err)
		}
		return a, c.AppArgs
	}
	if a, rest := parse("git@github.com:me/app.git", "mine", "--resume"); a.repoURL == "" || a.instanceID != "mine" || !slices.Equal(rest, []string{"--resume"}) {
		t.Errorf("url id: %+v %q", a, rest)
	}
	if a, rest := parse("fix-42", "-c"); a.instanceID != "fix-42" || !slices.Equal(rest, []string{"-c"}) {
		t.Errorf("existing instance: %q %q", a.instanceID, rest)
	}
	if a, rest := parse("explain", "fix-42"); a.instanceID != "" || !slices.Equal(rest, []string{"explain", "fix-42"}) {
		t.Errorf("prompt first: %q %q", a.instanceID, rest)
	}
	if a, rest := parse("-p", "https://example.com/a/b is down"); a.repoURL != "" || len(rest) != 2 {
		t.Errorf("prompt url: %q %q", a.repoURL, rest)
	}
	if a, rest := parse("--model", "opus"); a.instanceID != "" || !slices.Equal(rest, []string{"--model", "opus"}) {
		t.Errorf("--model opus: %q %q", a.instanceID, rest)
	}
	if a, _ := parse("-m", "x", "--mount=y:z", "--git-ro=/f", "--ssh-hosts", "a,b", "--ssh-hosts=c"); !slices.Equal(a.extraMounts, []string{"x", "y:z"}) || a.netrcSrc != "/f" || !slices.Equal(a.sshHosts, []string{"a", "b", "c"}) {
		t.Errorf("options: %+v", a)
	}
	if a, _ := parse("--git-ro", "-c"); !a.useNetrc || a.netrcSrc != "" {
		t.Errorf("--git-ro alone: %v %q", a.useNetrc, a.netrcSrc)
	}
}
