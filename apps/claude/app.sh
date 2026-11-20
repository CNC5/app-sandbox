# claude app for sandbox: Claude Code in an ephemeral container.
#
#   * $PWD is mounted at /projects/<name>; that stable in-container path is what
#     makes session history (and therefore --resume) survive across containers.
#   * Given a repo URL instead, a persistent clone under $CLAUDE_SANDBOX_INSTANCE_ROOT
#     is mounted at /projects/<instance-id> and becomes the project. The instance
#     id is the durable handle: same clone, same session history, new container.
#   * The container runs as the calling user's uid:gid, so files it writes into
#     mounted projects stay owned by you on the host.
#   * The container itself is --rm and holds no state. Everything persistent
#     lives in the sandbox's own Claude Code config (never the host's ~/.claude)
#     and the instance root, which are bind-mounted in.
#
# The app contract (see sandbox): this file defines the variables below plus app_usage and
# app_parse_arg; validate.sh and prepare.sh are sourced at top level at the right moments.

IMAGE="${CLAUDE_SANDBOX_IMAGE:-claude-sandbox:latest}"
APP_KEEP_PARENT=0   # prepare.sh sets 1 when something has to be cleaned up after the container

# The sandbox gets a Claude Code config of its own, not the host's ~/.claude:
# that directory and ~/.claude.json name hooks, MCP servers and a statusLine
# that the host's claude runs, so a writable mount of them would let the sandbox
# put commands on the host.
CONFIG_DIR="${CLAUDE_SANDBOX_CONFIG_DIR:-$STATE_ROOT/claude}"
CONFIG_JSON="${CLAUDE_SANDBOX_CONFIG_JSON:-$STATE_ROOT/claude.json}"
INSTANCE_ROOT="${CLAUDE_SANDBOX_INSTANCE_ROOT:-$STATE_ROOT/instances}"
NETRC_FILE="${CLAUDE_SANDBOX_NETRC:-${XDG_CONFIG_HOME:-$HOME/.config}/claude-sandbox/netrc}"

yolo=0
use_shell=0
forward_agent=0   # --git: forward the ssh agent, i.e. allow writes to remotes
use_netrc=0       # --git-ro: forward a netrc the forge has scoped to reads
netrc_src=""      # --git-ro=FILE overriding $NETRC_FILE
containers=0      # --containers: let buildah/podman build and run images
workdir_name=""

repo_url=""
repo_branch=""
instance_id=""
instance_dir=""
project_src=""
do_pull=0
do_list=0
rm_instance=""
force=0
positional_ok=1   # cleared once anything has been forwarded to claude

declare -a extra_mounts=()   # host_path:name pairs
declare -a ssh_hosts=()      # --ssh-hosts, validated

# --- helpers ---------------------------------------------------------------

# Is this token something `git clone` would accept? Deliberately conservative:
# every unrecognised token is forwarded to claude verbatim, so a false positive
# here silently eats somebody's prompt. Flags, prose (anything with whitespace)
# and plain directories are never URLs.
is_git_url() {
  local t="$1" p
  [[ -n "$t" ]] || return 1
  case "$t" in
    -*)            return 1 ;;   # a flag
    *[[:space:]]*) return 1 ;;   # prose, i.e. a prompt
    *[[:cntrl:]]*) return 1 ;;
  esac
  case "$t" in
    # scheme://[user@]host[:port]/path. A non-empty path is required so that a
    # bare 'https://example.com' in a prompt is not read as a repo.
    ssh://*|git://*|git+ssh://*|https://*|http://*)
      if [[ "${t#*://}" == */?* ]]; then return 0; fi ;;
    file://*) return 0 ;;        # always a local repo path
  esac
  # scp-like [user@]host:path. The host must be dotted (or localhost) and the
  # path must look like a repo, so 'TODO:fixme', 'note.txt:42' and 'C:\src'
  # cannot match.
  if [[ "$t" =~ ^([A-Za-z0-9._%+-]+@)?(([A-Za-z0-9-]+[.])+[A-Za-z]{2,}|localhost):[^/:].*$ ]]; then
    p="${t#*:}"
    if [[ "$p" == */* || "$p" == *.git ]]; then return 0; fi
  fi
  # A local path counts only when it is explicitly a bare repo that exists.
  # Plain directories are what -m and cd are for; cloning one on sight would be
  # a nasty surprise.
  if [[ "$t" == *.git && -d "${t/#\~/$HOME}" ]]; then return 0; fi
  return 1
}

# URL -> default instance id: the last path component minus .git. The owner is
# dropped because the id becomes /projects/<id> and the session-history key, and
# 'acme-webapp' reads worse than 'webapp' everywhere it shows up. Two repos with
# the same basename are caught by the origin check at clone time, which is where
# the collision can actually be explained.
repo_name_from_url() {
  local u="$1"
  u="${u%%#*}"; u="${u%%\?*}"                  # fragment, query string
  while [[ "$u" == */ ]]; do u="${u%/}"; done  # trailing slashes
  u="${u%.git}"
  u="${u##*/}"                                 # last path component
  u="${u##*:}"                                 # scp form with no path: git@h:repo
  printf '%s' "$u"
}

# Compare repo URLs by (host, path) so the ssh and https spellings of one repo
# do not look like a collision.
repo_key() {
  local u="$1"
  u="${u%%#*}"; u="${u%%\?*}"
  u="${u#*://}"; u="${u#*@}"
  # Drop an explicit :port so ssh://git@h:22/o/r and git@h:o/r compare equal.
  if [[ "$u" =~ ^([^/:]+):[0-9]+(/.*)?$ ]]; then
    u="${BASH_REMATCH[1]}${BASH_REMATCH[2]}"
  fi
  u="${u/:/\/}"                                # scp form: host:path -> host/path
  while [[ "$u" == */ ]]; do u="${u%/}"; done
  u="${u%.git}"
  printf '%s' "${u,,}"
}

instance_exists() { [[ -n "$1" && -e "$INSTANCE_ROOT/$1/.git" ]]; }

# Host git over a tree the sandbox has written to. Hooks and fsmonitor are both
# commands, so neither is honoured here. The read-only .git/config and
# .git/hooks mounts below already keep the sandbox from setting them; this
# covers trees it wrote to before those existed.
hgit() { git -c core.hooksPath=/dev/null -c core.fsmonitor=false "$@"; }

# --pull is the only thing allowed to change an existing tree, so it is timid on
# purpose: fast-forward or nothing, never on top of work in progress. When it
# refuses, the fix is an ordinary git command in --shell.
pull_instance() {
  local dir="$1" git_dir branch remote upstream counts ahead behind state
  hgit -C "$dir" rev-parse --is-inside-work-tree >/dev/null 2>&1 \
    || die "--pull: $dir is not a git work tree"
  git_dir="$(hgit -C "$dir" rev-parse --absolute-git-dir)"
  for state in rebase-merge rebase-apply MERGE_HEAD CHERRY_PICK_HEAD REVERT_HEAD BISECT_LOG; do
    if [[ -e "$git_dir/$state" ]]; then
      die "--pull: instance '$instance_id' has an unfinished operation ($state) — sort it out in --shell first"
    fi
  done
  branch="$(hgit -C "$dir" symbolic-ref --quiet --short HEAD)" \
    || die "--pull: instance '$instance_id' is on a detached HEAD"
  # Untracked files deliberately do not block a fast-forward: git already
  # refuses one that would clobber an untracked file, with a better message.
  [[ -z "$(hgit -C "$dir" status --porcelain --untracked-files=no)" ]] \
    || die "--pull: instance '$instance_id' has uncommitted changes — commit or stash them first"
  remote="$(hgit -C "$dir" config --get "branch.$branch.remote" 2>/dev/null || echo origin)"
  info "fetching $remote in $dir"
  hgit -C "$dir" fetch --prune --tags "$remote" || die "--pull: fetch from $remote failed"
  upstream="$(hgit -C "$dir" rev-parse --symbolic-full-name --verify --quiet '@{upstream}')" \
    || die "--pull: branch '$branch' has no upstream to fast-forward from"
  counts="$(hgit -C "$dir" rev-list --left-right --count "HEAD...@{upstream}")"
  ahead="${counts%%[[:space:]]*}"; behind="${counts##*[[:space:]]}"
  if [[ "$behind" -eq 0 ]]; then
    info "$branch is already up to date"
  elif [[ "$ahead" -gt 0 ]]; then
    die "--pull: '$branch' has diverged from ${upstream#refs/remotes/} ($ahead local, $behind remote) — merge or rebase it yourself"
  else
    hgit -C "$dir" merge --ff-only '@{upstream}' || die "--pull: fast-forward failed"
  fi
}

# Instances are just clones in a directory, so listing is a glob. '*/' skips the
# .tmp-* files that live alongside them, and the .git test skips .locks/.
list_instances() {
  local dir id origin branch dirty
  info "instances in $INSTANCE_ROOT"
  [[ -d "$INSTANCE_ROOT" ]] || return 0
  shopt -s nullglob
  for dir in "$INSTANCE_ROOT"/*/; do
    dir="${dir%/}"; id="${dir##*/}"
    [[ -e "$dir/.git" ]] || continue
    origin="$(hgit -C "$dir" remote get-url origin 2>/dev/null || echo -)"
    branch="$(hgit -C "$dir" symbolic-ref --quiet --short HEAD 2>/dev/null || echo 'detached')"
    dirty=""
    [[ -z "$(hgit -C "$dir" status --porcelain 2>/dev/null)" ]] || dirty=" *"
    printf '%-24s %-18s %s%s\n' "$id" "$branch" "$origin" "$dirty"
  done
  shopt -u nullglob
}

# Removing an instance throws away a work tree that lives nowhere else, so the
# bar is: nothing uncommitted, nothing unpushed. --force is the escape hatch.
remove_instance() {
  local id="$1" dir unpushed
  is_plausible_id "$id" || die "not a usable instance id: $id"
  dir="$INSTANCE_ROOT/$id"
  [[ -e "$dir/.git" ]] || die "no instance '$id' in $INSTANCE_ROOT"
  if [[ $force -eq 0 ]]; then
    [[ -z "$(hgit -C "$dir" status --porcelain)" ]] \
      || die "instance '$id' has uncommitted or untracked files — look at $dir, or use --force"
    unpushed="$(hgit -C "$dir" log --branches --not --remotes --format=%h -1 2>/dev/null || true)"
    [[ -z "$unpushed" ]] \
      || die "instance '$id' has commits that are on no remote — push them, or use --force"
  fi
  rm -rf -- "$dir" "$INSTANCE_ROOT/.locks/$id.lock"
  info "removed $dir"
  # Session history is keyed by container path and is not ours to delete.
  info "session history for $PROJECT_ROOT/$id remains in $CONFIG_DIR/projects/-projects-$id"
}

# --ssh-hosts takes a comma list and may repeat. Names go into a generated ssh
# config, so allow only what a hostname or ~/.ssh/config alias can contain.
add_ssh_hosts() {
  local h list
  IFS=, read -ra list <<< "$1"
  for h in "${list[@]}"; do
    [[ -n "$h" ]] || continue
    [[ "$h" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || die "--ssh-hosts: not a usable host name: $h"
    ssh_hosts+=("$h")
  done
}

# --- usage -----------------------------------------------------------------
app_usage() {
  cat <<EOF
Usage: $PROG [sandbox options] [claude args...]
       $PROG [sandbox options] <repo-url> [instance-id] [claude args...]

Runs Claude Code in an ephemeral Docker container. The current directory is
mounted at $PROJECT_ROOT/<name> and becomes the working directory. Given a repo
URL, a persistent clone is used as the project instead and \$PWD is not mounted.

Sandbox options:
  -m, --mount DIR[:NAME]  Also mount DIR at $PROJECT_ROOT/NAME (default NAME =
                          basename of DIR). Repeatable. Each extra mount is
                          passed to claude as --add-dir.
  -w, --workdir NAME      Name for the \$PWD mount (default: basename \$PWD).
                          This name is the session-history key — change it and
                          --resume no longer sees the old sessions.
      --git               Forward \$SSH_AUTH_SOCK, letting the sandbox reach git
                          remotes. Off by default: with no agent there is no
                          credential in the container at all, so it cannot push
                          — review on the host and push from there. Forwarding
                          is all-or-nothing, so this re-enables fetch too.
                          The --git-ro netrc is forwarded as well, if present.
      --git-ro[=FILE]     Forward a read-only HTTPS credential instead. FILE is
                          a netrc holding a token you scoped to reads on the
                          forge (default: \$CLAUDE_SANDBOX_NETRC, below). git
                          fetch, git clone and 'go mod download' then reach
                          private repos, and push is refused by the forge. Not
                          combinable with --git, which can push.
      --containers        Let buildah and podman build and run images inside
                          the sandbox, rootless. Lifts Docker's seccomp,
                          AppArmor and /proc masking for this container,
                          keeps setuid working (newuidmap), and gives it
                          throwaway image storage.
      --ssh-hosts H[,H...]
                          Make these ssh hosts usable in the sandbox. Each is
                          resolved with 'ssh -G' on the host (HostName, User,
                          Port); identity files that exist are loaded into a
                          dedicated ssh-agent holding only those keys, whose
                          socket is forwarded. The key files themselves are
                          never mounted. Repeatable. Not combinable with --git.
      --yolo              Add --dangerously-skip-permissions.
      --shell             Start an interactive bash shell instead of claude.
EOF
  core_usage_options
  cat <<EOF

Repo instances:
  <repo-url> [id]         Clone the repo into the instance root and work there.
                          Default id is the repo name. Running it again reuses
                          that tree exactly as you left it. The id is also the
                          session-history key, so --resume works across runs.
  -i, --instance ID       Select an existing instance unambiguously.
      --repo URL          Give the repo URL unambiguously (skips detection).
      --branch NAME       Branch to check out. Initial clone only.
      --pull              Fetch and fast-forward before starting. Refuses a
                          dirty, detached or diverged tree.
      --list-instances    List instances and exit.
      --rm-instance ID    Delete an instance and exit. Refuses to drop
                          uncommitted or unpushed work unless --force.
      --force             With --rm-instance: delete anyway.

Instances are cloned on the host, so your ssh config, known_hosts and credential
helpers apply — and '--net none' still gets you a populated tree.

Everything else is forwarded verbatim to claude, so these work as expected:
  $PROG --resume
  $PROG -c
  $PROG -p 'summarise this repo'
Positional arguments are only inspected before the first forwarded one, so
  $PROG -p 'https://example.com/a/b is down'   # a prompt, not a clone
  $PROG --model opus                           # 'opus' is never an instance id
Use -- to stop sandbox option parsing and forward the rest untouched.

Environment:
  CLAUDE_SANDBOX_IMAGE (default: $IMAGE)
EOF
  core_usage_env
  cat <<EOF
  CLAUDE_SANDBOX_CONFIG_DIR (default: $CONFIG_DIR)
  CLAUDE_SANDBOX_CONFIG_JSON (default: $CONFIG_JSON)
  CLAUDE_SANDBOX_INSTANCE_ROOT (default: $INSTANCE_ROOT)
  CLAUDE_SANDBOX_NETRC (default: $NETRC_FILE)
EOF
}

# --- argument parsing ------------------------------------------------------
# Called with the arguments from the first one the core did not recognise. Sets APP_SHIFT to
# how many it consumed (always at least one: what is not ours is forwarded to claude).
app_parse_arg() {
  APP_SHIFT=1
  case "$1" in
    -m|--mount)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      extra_mounts+=("$2"); APP_SHIFT=2 ;;
    --mount=*)   extra_mounts+=("${1#*=}") ;;
    -w|--workdir)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      workdir_name="$2"; APP_SHIFT=2 ;;
    --workdir=*) workdir_name="${1#*=}" ;;
    --ssh-hosts)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      add_ssh_hosts "$2"; APP_SHIFT=2 ;;
    --ssh-hosts=*) add_ssh_hosts "${1#*=}" ;;
    -i|--instance)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      instance_id="$(sanitize "$2")"
      is_plausible_id "$instance_id" || die "not a usable instance id: $2"
      APP_SHIFT=2 ;;
    --instance=*)
      instance_id="$(sanitize "${1#*=}")"
      is_plausible_id "$instance_id" || die "not a usable instance id: ${1#*=}"
      ;;
    --repo)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      [[ -z "$repo_url" ]] || die "repo given twice ($repo_url and $2)"
      repo_url="$2"; APP_SHIFT=2 ;;
    --repo=*)
      [[ -z "$repo_url" ]] || die "repo given twice ($repo_url and ${1#*=})"
      repo_url="${1#*=}" ;;
    --branch)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      repo_branch="$2"; APP_SHIFT=2 ;;
    --branch=*)  repo_branch="${1#*=}" ;;
    --rm-instance)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      rm_instance="$(sanitize "$2")"; APP_SHIFT=2 ;;
    --rm-instance=*) rm_instance="$(sanitize "${1#*=}")" ;;
    --pull)      do_pull=1 ;;
    --list-instances) do_list=1 ;;
    --force)     force=1 ;;
    --git)       forward_agent=1 ;;
    --git-ro)    use_netrc=1 ;;
    --git-ro=*)  use_netrc=1; netrc_src="${1#*=}" ;;
    --containers) containers=1 ;;
    --yolo)      yolo=1 ;;
    --shell)     use_shell=1 ;;
    *)
      # Positional arguments: [<repo-url>] [<instance-id>]. Only tokens that
      # arrive before anything has been forwarded are candidates — once a claude
      # argument has been seen, everything after it is forwarded too. That is
      # what keeps '$PROG -p https://…' and '$PROG --model opus' working, and it
      # makes the rule statable in one line: the repo and its id come first, or
      # you use --repo/-i.
      if [[ $positional_ok -eq 1 && "$1" != -* ]]; then
        if [[ -z "$repo_url" ]] && is_git_url "$1"; then
          repo_url="$1"; return 0
        fi
        if [[ -z "$instance_id" ]] && is_plausible_id "$1"; then
          # With a URL in hand the next bare token is the id by definition. On
          # its own, a token is an id only if that instance already exists;
          # otherwise it is prompt text and must reach claude untouched.
          if [[ -n "$repo_url" ]] || instance_exists "$(sanitize "$1")"; then
            instance_id="$(sanitize "$1")"; return 0
          fi
        fi
      fi
      app_args+=("$1"); positional_ok=0 ;;
  esac
}
