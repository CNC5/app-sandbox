# Shared helpers. Sourced by sandbox and, through it, by every app.

die() { printf '%s: %s\n' "$PROG" "$*" >&2; exit 1; }
warn() { printf '%s: %s\n' "$PROG" "$*" >&2; }
info() { printf '%s: %s\n' "$PROG" "$*" >&2; }

# --- helpers ---------------------------------------------------------------
# Defined up here rather than next to their first use because the argument
# parser calls them, and bash resolves functions at call time.

sanitize() {
  # Container path component: keep it boring and filesystem-safe.
  local s="${1//[^A-Za-z0-9._-]/-}"
  s="${s#-}"; s="${s#.}"
  [[ -n "$s" ]] || s=project
  printf '%s' "$s"
}

# Ids become a path component, a container-name fragment and the session-history
# key. Require what sanitize() would leave untouched, starting with an
# alphanumeric — that also keeps ids from colliding with the .lock and .tmp-*
# files that live beside them, and rejects the '.' that sanitize('..') returns.
is_plausible_id() { [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]]; }
