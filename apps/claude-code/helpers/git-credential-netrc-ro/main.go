// git-credential-netrc-ro answers `git credential fill` out of a netrc file.
//
// `sandbox claude-code --git-ro` mounts a netrc holding a token whose scope on the forge is
// read-only, so the sandbox can fetch private repos and Go modules without being able to push. Go
// reads such a file natively (GOAUTH defaults to netrc); git does not, and Debian ships
// contrib/credential/netrc as an empty directory, so this is the missing half.
//
// Read-only in two senses, and only one of them is load-bearing. What actually refuses a push is
// the token's scope, decided on the forge — not anything here. The lesser sense is that this
// helper implements `get` and accepts `store` and `erase` without acting on them, so git can never
// rewrite the file it reads.
//
// Wired in at the system level (/etc/gitconfig) rather than by the launcher: with no netrc mounted
// it finds nothing and git falls through to the next helper, which is exactly the no-credential
// behaviour of a default sandbox.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

type request struct{ host, protocol, username string }

// readRequest reads key=value lines up to a blank line.
func readRequest(r io.Reader) request {
	var q request
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			break
		}
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "host":
			q.host = v
		case "protocol":
			q.protocol = v
		case "username":
			q.username = v
		}
	}
	return q
}

// lookup finds the login and password for host in a netrc. On a non-default port git asks for
// `host=forge.corp:3000`, and so the netrc needs a `machine forge.corp:3000` entry. That is not a
// quirk worth papering over: Go resolves netrc by the URL's host:port verbatim, so on such a forge
// the port-qualified spelling is the *only* one Go will match, and the sandbox needs one file both
// halves agree on. Prefer it here too — then fall back to the bare host, so the port-less spelling
// still works for git alone. `default` is netrc's catch-all and comes last.
//
// netrc is a stream of whitespace-separated tokens, not a line format: an entry may be spread over
// several lines or sit entirely on one. So scan tokens and keep one bit of state — which entry we
// are inside. First entry of a given kind wins, the way curl and ftp resolve a netrc.
func lookup(netrc, host string) (login, password string) {
	bare, _, _ := strings.Cut(host, ":")
	type cred struct{ login, password string }
	found := map[string]*cred{"exact": {}, "bare": {}, "default": {}}
	state, key, macdef := "", "", false
	for _, line := range strings.Split(netrc, "\n") {
		fields := strings.Fields(line)
		// A macdef body runs to the next blank line and is not made of netrc tokens.
		if macdef {
			if len(fields) == 0 {
				macdef = false
			}
			continue
		}
	tokens:
		for _, t := range fields {
			if key != "" {
				// The previous token was a keyword, so this one is its value.
				switch key {
				case "machine":
					switch t {
					case host:
						state = "exact" // host:port, or host on :443
					case bare:
						state = "bare"
					default:
						state = "other"
					}
				case "login":
					if c := found[state]; c != nil && c.login == "" {
						c.login = t
					}
				case "password":
					if c := found[state]; c != nil && c.password == "" {
						c.password = t
					}
				}
				// `account` needs no case: consuming its value here is the whole point, so the
				// value can never be mistaken for a keyword.
				key = ""
				continue
			}
			switch t {
			case "machine", "login", "password", "account":
				key = t
			case "default":
				state = "default"
			case "macdef":
				macdef = true
				break tokens
			}
		}
	}
	for _, k := range []string{"exact", "bare"} {
		if c := found[k]; c.password != "" {
			return c.login, c.password
		}
	}
	return found["default"].login, found["default"].password
}

func main() {
	if len(os.Args) < 2 || os.Args[1] != "get" {
		return
	}
	path := os.Getenv("NETRC")
	if path == "" {
		path = os.Getenv("HOME") + "/.netrc"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	q := readRequest(os.Stdin)
	// A netrc password crosses the wire as HTTP Basic. Only ever under TLS.
	if q.host == "" || q.protocol != "https" {
		return
	}
	login, password := lookup(string(data), q.host)
	if password == "" {
		return
	}
	if login == "" {
		login = q.username // no login in the file: keep the name git had
	}
	if login != "" {
		fmt.Printf("username=%s\n", login)
	}
	fmt.Printf("password=%s\n", password)
}
