package claudecode

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"app-sandbox/internal/launcher"
	"app-sandbox/internal/msg"
)

type sshSetup struct {
	hosts   []string // every listed host and the jump hosts they need, once
	idHosts []string // the hosts that got identities
	idPaths []string // the identity files loaded into the dedicated agent
}

// sshHost is what `ssh -G` resolves for one host.
type sshHost struct {
	hostName, user, port string
	identities           []string // canonical paths of identity files that exist
	jumps                []string // ProxyJump entries, [user@]host[:port], in order
}

// jumpEntry is one ProxyJump hop as `ssh -G` prints it (URIs already folded to this form). Only
// the host part is captured: it gets a stanza of its own, the user and port override that.
var jumpEntry = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?([A-Za-z0-9][A-Za-z0-9._-]*)(?::[0-9]+)?$`)

func resolveSSHHost(h string) (sshHost, error) {
	out, err := exec.Command("ssh", "-G", h).Output()
	if err != nil {
		return sshHost{}, fmt.Errorf("--ssh-hosts: 'ssh -G %s' failed", h)
	}
	return parseSSHG(h, string(out)), nil
}

func parseSSHG(h, out string) sshHost {
	var s sshHost
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		v = strings.TrimSpace(v)
		switch k {
		case "hostname":
			s.hostName = v
		case "user":
			s.user = v
		case "port":
			s.port = v
		case "identityfile":
			f := launcher.ExpandTilde(v)
			if isFile(f) {
				if p, err := launcher.Canonical(f); err == nil && !slices.Contains(s.identities, p) {
					s.identities = append(s.identities, p)
				}
			}
		case "proxyjump":
			if v != "none" {
				s.jumps = strings.Split(v, ",")
			}
		case "proxycommand":
			if v != "none" {
				msg.Warn("--ssh-hosts: %s uses %s, which does not exist in the sandbox — ignored", h, k)
			}
		}
	}
	return s
}

var agentPID = regexp.MustCompile(`(?m)^SSH_AGENT_PID=([0-9]+);`)

// setupSSHHosts makes the listed hosts usable in here. ~/.ssh/config is still not mounted — a
// minimal one is generated from what `ssh -G` resolves on the host, so aliases and per-host users
// and ports carry over without key paths that mean nothing in the container. A host's ProxyJump is
// passed through, and each jump host is set up as if it had been listed too, recursively — so the
// hops resolve in the container the way they do on the host, with their own keys in the agent.
//
// Identity files are the sensitive part. They are loaded into a dedicated agent started here,
// holding only the keys of the listed hosts; its socket is what gets forwarded. The private keys
// are never mounted, so the sandbox can use them but not read them, and the host's own agent stays
// withheld. Each host's stanza names the public keys of its own identity files with
// IdentitiesOnly, so a host is offered only the keys that ssh would have offered it on the host.
//
// The agent has to be killed when the container exits, which an exec of docker would prevent — so
// registering its cleanup makes docker run as a child instead.
func (a *App) setupSSHHosts(r *launcher.Run) (sshSetup, error) {
	var s sshSetup
	if len(a.sshHosts) == 0 {
		return s, nil
	}
	if a.forwardAgent {
		return s, errors.New("--ssh-hosts and --git contradict each other: --git forwards your whole agent, --ssh-hosts a dedicated one holding only the listed hosts' keys. Pick one.")
	}
	if a.useNetrc {
		msg.Warn("--git-ro with --ssh-hosts: an ssh identity can push, so the sandbox is no longer read-only")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		return s, errors.New("--ssh-hosts needs ssh on the host")
	}
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "app-sandbox-ssh.")
	if err != nil {
		return s, err
	}
	pid := 0
	r.OnExit(func() {
		if pid != 0 {
			syscall.Kill(pid, syscall.SIGTERM)
		}
		os.RemoveAll(dir)
	})
	if err := os.Mkdir(filepath.Join(dir, "ids"), 0o777); err != nil {
		return s, err
	}
	cfgPath := filepath.Join(dir, "config")
	cfg, err := os.OpenFile(cfgPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return s, err
	}
	defer cfg.Close()
	sock := filepath.Join(dir, "agent.sock")
	agentEnv := append(os.Environ(), "SSH_AUTH_SOCK="+sock)
	listKeys := func() []string {
		c := exec.Command("ssh-add", "-L")
		c.Env = agentEnv
		out, _ := c.Output()
		return strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	}
	keyIndex := map[string]int{}
	h0 := os.Getenv("HOME")

	queue := slices.Clone(a.sshHosts)
	for i := 0; i < len(queue); i++ {
		h := queue[i]
		if slices.Contains(s.hosts, h) {
			continue
		}
		s.hosts = append(s.hosts, h)
		res, err := resolveSSHHost(h)
		if err != nil {
			return s, err
		}
		if res.hostName == "" {
			return s, fmt.Errorf("--ssh-hosts: could not resolve a hostname for %s", h)
		}
		kh := res.hostName
		if res.port != "22" && res.port != "" {
			kh = "[" + res.hostName + "]:" + res.port
		}
		if exec.Command("ssh-keygen", "-F", kh, "-f", h0+"/.ssh/known_hosts").Run() != nil {
			msg.Warn("--ssh-hosts: %s (%s) is not in ~/.ssh/known_hosts — connect once on the host first", h, kh)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Host %s\n  HostName %s\n", h, res.hostName)
		if res.user != "" {
			fmt.Fprintf(&b, "  User %s\n", res.user)
		}
		if res.port != "" {
			fmt.Fprintf(&b, "  Port %s\n", res.port)
		}
		if len(res.jumps) > 0 {
			for _, j := range res.jumps {
				m := jumpEntry.FindStringSubmatch(j)
				if m == nil {
					return s, fmt.Errorf("--ssh-hosts: %s jumps through %q, which is not a usable [user@]host[:port]", h, j)
				}
				queue = append(queue, m[1])
			}
			fmt.Fprintf(&b, "  ProxyJump %s\n", strings.Join(res.jumps, ","))
		}
		b.WriteString("  StrictHostKeyChecking yes\n")
		if len(res.identities) > 0 {
			b.WriteString("  IdentitiesOnly yes\n")
		}
		for _, f := range res.identities {
			if keyIndex[f] == 0 {
				if pid == 0 {
					agent := exec.Command("ssh-agent", "-s", "-a", sock)
					agent.Stderr = os.Stderr
					out, err := agent.Output()
					if err != nil {
						return s, errors.New("--ssh-hosts: could not start ssh-agent")
					}
					if m := agentPID.FindStringSubmatch(string(out)); m != nil {
						pid, _ = strconv.Atoi(m[1])
					}
				}
				before := listKeys()
				add := exec.Command("ssh-add", f)
				add.Env = agentEnv
				add.Stdin, add.Stdout, add.Stderr = os.Stdin, os.Stdout, os.Stderr
				if add.Run() != nil {
					return s, fmt.Errorf("--ssh-hosts: could not load identity %s for %s", f, h)
				}
				pub := ""
				for _, k := range listKeys() {
					if k != "" && !slices.Contains(before, k) {
						pub = k
						break
					}
				}
				if pub == "" {
					return s, fmt.Errorf("--ssh-hosts: %s was loaded but its public key is not in the agent", f)
				}
				keyIndex[f] = len(keyIndex) + 1
				s.idPaths = append(s.idPaths, f)
				if err := os.WriteFile(filepath.Join(dir, "ids", strconv.Itoa(keyIndex[f])+".pub"), []byte(pub+"\n"), 0o666); err != nil {
					return s, err
				}
			}
			fmt.Fprintf(&b, "  IdentityFile %s/.ssh/ids/%d.pub\n", home, keyIndex[f])
		}
		if _, err := cfg.WriteString(b.String()); err != nil {
			return s, err
		}
		if len(res.identities) > 0 {
			s.idHosts = append(s.idHosts, h)
		}
	}
	r.Mount(cfgPath + ":" + home + "/.ssh/config:ro")
	r.Mount(filepath.Join(dir, "ids") + ":" + home + "/.ssh/ids:ro")
	if pid != 0 {
		r.Mount(sock + ":/ssh-agent")
		r.Env("SSH_AUTH_SOCK=/ssh-agent")
		msg.Info("--ssh-hosts: dedicated agent holds %d key(s) for %s; key files are not mounted", len(keyIndex), strings.Join(s.idHosts, " "))
	}
	return s, nil
}
