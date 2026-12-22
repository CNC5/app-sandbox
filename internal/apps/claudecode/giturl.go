package claudecode

import (
	"os"
	"regexp"
	"strings"
	"unicode"

	"claude-sandbox/internal/launcher"
)

var (
	sshHostName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	scpLike     = regexp.MustCompile(`^([A-Za-z0-9._%+-]+@)?(([A-Za-z0-9-]+[.])+[A-Za-z]{2,}|localhost):[^/:].*$`)
	portInKey   = regexp.MustCompile(`^([^/:]+):[0-9]+(/.*)?$`)
)

// isGitURL reports whether `git clone` would accept t. Deliberately conservative: every
// unrecognised token is forwarded to claude verbatim, so a false positive here silently eats
// somebody's prompt. Flags, prose (anything with whitespace) and plain directories are never URLs.
func isGitURL(t string) bool {
	if t == "" || strings.HasPrefix(t, "-") {
		return false
	}
	for _, r := range t {
		if strings.ContainsRune(" \t\n\v\f\r", r) || unicode.IsControl(r) {
			return false // prose, i.e. a prompt
		}
	}
	for _, scheme := range []string{"ssh://", "git://", "git+ssh://", "https://", "http://"} {
		if strings.HasPrefix(t, scheme) {
			// scheme://[user@]host[:port]/path. A non-empty path is required so that a bare
			// 'https://example.com' in a prompt is not read as a repo.
			_, rest, _ := strings.Cut(t, "://")
			if i := strings.Index(rest, "/"); i >= 0 && i < len(rest)-1 {
				return true
			}
		}
	}
	if strings.HasPrefix(t, "file://") {
		return true // always a local repo path
	}
	// scp-like [user@]host:path. The host must be dotted (or localhost) and the path must look like
	// a repo, so 'TODO:fixme', 'note.txt:42' and 'C:\src' cannot match.
	if scpLike.MatchString(t) {
		_, p, _ := strings.Cut(t, ":")
		if strings.Contains(p, "/") || strings.HasSuffix(p, ".git") {
			return true
		}
	}
	// A local path counts only when it is explicitly a bare repo that exists. Plain directories
	// are what -m and cd are for; cloning one on sight would be a nasty surprise.
	if strings.HasSuffix(t, ".git") {
		if fi, err := os.Stat(launcher.ExpandTilde(t)); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

func stripQueryFragment(u string) string {
	u, _, _ = strings.Cut(u, "#")
	u, _, _ = strings.Cut(u, "?")
	return u
}

// repoNameFromURL is the default instance id: the last path component minus .git. The owner is
// dropped because the id becomes /projects/<id> and the session-history key, and 'acme-webapp'
// reads worse than 'webapp' everywhere it shows up. Two repos with the same basename are caught by
// the origin check at clone time, which is where the collision can actually be explained.
func repoNameFromURL(u string) string {
	u = strings.TrimRight(stripQueryFragment(u), "/")
	u = strings.TrimSuffix(u, ".git")
	u = u[strings.LastIndex(u, "/")+1:]
	return u[strings.LastIndex(u, ":")+1:] // scp form with no path: git@h:repo
}

// repoKey compares repo URLs by (host, path) so the ssh and https spellings of one repo do not look
// like a collision.
func repoKey(u string) string {
	u = stripQueryFragment(u)
	if _, rest, ok := strings.Cut(u, "://"); ok {
		u = rest
	}
	if _, rest, ok := strings.Cut(u, "@"); ok {
		u = rest
	}
	// Drop an explicit :port so ssh://git@h:22/o/r and git@h:o/r compare equal.
	if m := portInKey.FindStringSubmatch(u); m != nil {
		u = m[1] + m[2]
	}
	u = strings.Replace(u, ":", "/", 1) // scp form: host:path -> host/path
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, ".git")
	return strings.ToLower(u)
}
