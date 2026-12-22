// Package ids holds the naming rules shared by every app: container path components, profile and
// instance ids.
package ids

import (
	"regexp"
	"strings"
)

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// Sanitize makes s a boring, filesystem-safe container path component.
func Sanitize(s string) string {
	s = unsafeChars.ReplaceAllString(s, "-")
	s = strings.TrimPrefix(s, "-")
	s = strings.TrimPrefix(s, ".")
	if s == "" {
		s = "project"
	}
	return s
}

var plausibleID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// IsPlausibleID reports whether s can be an id. Ids become a path component, a container-name
// fragment and the session-history key. Require what Sanitize would leave untouched, starting with
// an alphanumeric — that also keeps ids from colliding with the .lock and .tmp-* files that live
// beside them, and rejects the '.' that Sanitize("..") returns.
func IsPlausibleID(s string) bool { return plausibleID.MatchString(s) }
