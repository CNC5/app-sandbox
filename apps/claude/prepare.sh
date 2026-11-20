# claude app: clone the instance, mount the project and the sandbox's Claude config, decide what
# git and ssh credentials the sandbox gets, and build the claude command line.
# Sourced at top level by sandbox, after the build and the seal checks, so everything it declares
# is global and $exit_* / $NET are known.

# --- clone / update the instance -------------------------------------------
# The clone runs on the HOST, with host git. It has to: SSH host aliases from
# ~/.ssh/config, known_hosts and credential helpers all live there and none of
# them exist inside the image. It also means --net none still gets you a
# populated tree. Placed after the build so '--build --no-run' never touches the
# network.
if [[ -n "$instance_id" ]]; then
  command -v git >/dev/null 2>&1 || \
    die "git not found in PATH — instances are cloned on the host so they can use your ssh config and credential helpers"
  mkdir -p "$INSTANCE_ROOT"

  # Serialise setup only. Two sessions sharing one tree afterwards is allowed
  # (and useful, e.g. one --shell alongside claude); it is the clone that must
  # not race. Locks live in their own subdirectory, never inside the instance:
  # a lock file has to outlive the run that took it (deleting one you hold is a
  # race), so keeping them out of the root leaves it holding only instances.
  lock_fd=
  if command -v flock >/dev/null 2>&1; then
    mkdir -p "$INSTANCE_ROOT/.locks"
    exec {lock_fd}>"$INSTANCE_ROOT/.locks/$instance_id.lock"
    flock "$lock_fd"
  fi

  if [[ ! -e "$instance_dir/.git" ]]; then
    [[ -n "$repo_url" ]] || die "no instance '$instance_id' and no repo URL to create it from"
    [[ ! -e "$instance_dir" ]] || \
      die "$instance_dir exists but is not a git clone — remove it or choose another id"
    info "cloning $repo_url into $instance_dir"
    declare -a clone_opts=()
    [[ -z "$repo_branch" ]] || clone_opts+=(--branch "$repo_branch")
    # Clone into a sibling temp dir and rename it into place, so an interrupted
    # clone can never leave a half-populated tree that the next run reuses as if
    # it were finished.
    clone_tmp="$(mktemp -d "$INSTANCE_ROOT/.tmp-$instance_id.XXXXXX")"
    trap 'rm -rf -- "$clone_tmp"' EXIT
    git clone ${clone_opts[@]+"${clone_opts[@]}"} -- "$repo_url" "$clone_tmp/repo" \
      || die "clone failed: $repo_url"
    mv -- "$clone_tmp/repo" "$instance_dir"
    rmdir -- "$clone_tmp"
    trap - EXIT
  else
    # Existing instance: the tree is reused exactly as it is. That is the whole
    # point of an instance — work in progress survives. Only --pull may touch it.
    origin_url="$(hgit -C "$instance_dir" remote get-url origin 2>/dev/null || true)"
    if [[ -n "$repo_url" && -n "$origin_url" ]]; then
      if [[ "$(repo_key "$repo_url")" != "$(repo_key "$origin_url")" ]]; then
        die "instance '$instance_id' is a clone of $origin_url, not $repo_url — give it its own id: $PROG <url> <id>"
      elif [[ "$repo_url" != "$origin_url" ]]; then
        warn "instance '$instance_id' has origin $origin_url; reusing it for $repo_url"
      fi
    fi
    if [[ -n "$repo_branch" ]]; then
      cur_branch="$(hgit -C "$instance_dir" symbolic-ref --quiet --short HEAD 2>/dev/null || true)"
      [[ "$cur_branch" == "$repo_branch" ]] || \
        die "--branch applies to the initial clone only; instance '$instance_id' is on ${cur_branch:-a detached HEAD}"
    fi
    [[ $do_pull -eq 0 ]] || pull_instance "$instance_dir"
    info "reusing instance $instance_id ($(hgit -C "$instance_dir" symbolic-ref --quiet --short HEAD 2>/dev/null || echo 'detached HEAD'), $instance_dir)"
  fi

  [[ -z "$lock_fd" ]] || exec {lock_fd}>&-

  # $PWD is invisible in this mode, so say so once rather than let someone
  # wonder why claude cannot see the directory they launched from.
  info "working in $PROJECT_ROOT/$instance_id (\$PWD is not mounted)"

  running="$(docker ps --filter "name=^claude-sandbox-$instance_id-[0-9]\+\$" --format '{{.Names}}' 2>/dev/null || true)"
  [[ -z "$running" ]] || warn "instance '$instance_id' is already open in $running"
fi

# --- mounts ----------------------------------------------------------------
declare -a mount_flags=()
declare -A used_names=()

# A mounted repo is read-write except for .git/config and .git/hooks. Both can
# name commands, host git runs them — the launcher's own --pull and
# --list-instances, your push after review — and neither shows up in the diff
# you review. A file bind mount cannot be renamed over, so `git config` writes
# (git remote add, push -u) fail in here; do those on the host.
protect_git() {
  local src="$1" dst="$2"
  [[ -d "$src/.git" ]] || return 0
  if [[ -f "$src/.git/config" ]]; then
    mount_flags+=(-v "$src/.git/config:$dst/.git/config:ro")
  fi
  # Create it first: an absent hooks dir would be the sandbox's to create.
  mkdir -p "$src/.git/hooks"
  mount_flags+=(-v "$src/.git/hooks:$dst/.git/hooks:ro")
}

host_pwd="$(pwd -P)"
if [[ -n "$instance_id" ]]; then
  # The clone is the project: $PWD is not mounted at all, so nothing outside the
  # instance is reachable, and /projects/<id> is both the working directory and
  # the session-history key.
  project_src="$(readlink -f "$instance_dir")"
  workdir_name="$instance_id"
else
  project_src="$host_pwd"
  [[ -n "$workdir_name" ]] || workdir_name="$(basename "$host_pwd")"
  workdir_name="$(sanitize "$workdir_name")"
fi
used_names["$workdir_name"]="$project_src"
mount_flags+=(-v "$project_src:$PROJECT_ROOT/$workdir_name")
protect_git "$project_src" "$PROJECT_ROOT/$workdir_name"

declare -a add_dir_args=()
for spec in ${extra_mounts[@]+"${extra_mounts[@]}"}; do
  name=""
  path="$spec"
  # Split on the LAST colon, so absolute paths with no name still work.
  if [[ "$spec" == *:* ]]; then
    candidate_name="${spec##*:}"
    candidate_path="${spec%:*}"
    if [[ -n "$candidate_name" && -n "$candidate_path" && "$candidate_name" != */* ]]; then
      path="$candidate_path"
      name="$candidate_name"
    fi
  fi
  path="${path/#\~/$HOME}"
  [[ -e "$path" ]] || die "mount source does not exist: $path"
  path="$(readlink -f "$path")"
  [[ -d "$path" ]] || die "mount source is not a directory: $path"
  [[ -n "$name" ]] || name="$(basename "$path")"
  name="$(sanitize "$name")"
  if [[ -n "${used_names[$name]+x}" ]]; then
    die "mount name '$name' is already used by ${used_names[$name]} — disambiguate with -m $path:OTHERNAME"
  fi
  used_names["$name"]="$path"
  mount_flags+=(-v "$path:$PROJECT_ROOT/$name")
  protect_git "$path" "$PROJECT_ROOT/$name"
  add_dir_args+=(--add-dir "$PROJECT_ROOT/$name")
done

# --- persistent Claude Code state -----------------------------------------
# Bind-mounting a missing source makes Docker create a directory, which would
# break .claude.json, so make sure both exist with the right type first. They
# hold the sandbox's Claude login, hence the umask.
if [[ ! -e "$CONFIG_JSON" ]]; then
  ( umask 077; mkdir -p "$(dirname "$CONFIG_JSON")"; printf '{}\n' > "$CONFIG_JSON" )
  info "new sandbox config in $CONFIG_DIR — log in once; host sessions and settings are not shared"
fi
( umask 077; mkdir -p "$CONFIG_DIR" )
[[ -f "$CONFIG_JSON" ]] || die "$CONFIG_JSON exists but is not a regular file"

mount_flags+=(-v "$CONFIG_DIR:$CONTAINER_HOME/.claude")
mount_flags+=(-v "$CONFIG_JSON:$CONTAINER_HOME/.claude.json")

# --- host conveniences -----------------------------------------------------
[[ -f "$HOME/.gitconfig" ]] && mount_flags+=(-v "$HOME/.gitconfig:$CONTAINER_HOME/.gitconfig:ro")
[[ -e /etc/localtime ]] && mount_flags+=(-v "/etc/localtime:/etc/localtime:ro")

# The image has no ~/.ssh, so under --git an SSH git operation would fail host-key
# verification even with the agent socket forwarded. known_hosts is the one
# piece of ~/.ssh that is both safe to share and actually required. ~/.ssh/config
# is deliberately NOT mounted: it names key files, agents and ProxyJump hosts
# that do not exist in here — which is also why cloning happens on the host.
# For a host you have never connected to, add
#   -e GIT_SSH_COMMAND='ssh -o StrictHostKeyChecking=accept-new'
[[ -f "$HOME/.ssh/known_hosts" ]] && \
  mount_flags+=(-v "$HOME/.ssh/known_hosts:$CONTAINER_HOME/.ssh/known_hosts:ro")

# A [user] block reached through `includeIf "gitdir:..."` cannot match inside the
# container, where repos live under /projects. Resolve the identity the host
# would actually use for the directory we are about to mount as the project and
# forward it instead. Override with -e GIT_AUTHOR_NAME=... — the launcher's own
# values are emitted first precisely so that yours win.
git_id() { hgit -C "$project_src" config --get "$1" 2>/dev/null || true; }
git_name="$(git_id user.name)"
git_email="$(git_id user.email)"
if [[ -n "$git_name" ]]; then
  auto_env+=(-e "GIT_AUTHOR_NAME=$git_name" -e "GIT_COMMITTER_NAME=$git_name")
fi
if [[ -n "$git_email" ]]; then
  auto_env+=(-e "GIT_AUTHOR_EMAIL=$git_email" -e "GIT_COMMITTER_EMAIL=$git_email")
fi
# An instance lives outside every path an includeIf "gitdir:" block knows about,
# so an identity that only exists in such a block silently disappears here — and
# only shows up as a failed commit twenty minutes later.
if [[ -n "$instance_id" && ( -z "$git_name" || -z "$git_email" ) ]]; then
  warn "no git identity resolves for $project_src — commits in this sandbox will fail."
  warn "key it off the remote instead of the path, e.g."
  warn "  [includeIf \"hasconfig:remote.*.url:git@github.com:acme/**\"] path = ~/.gitconfig-acme"
  warn "or pass -e GIT_AUTHOR_NAME=... -e GIT_AUTHOR_EMAIL=..."
fi

# Nothing in the container can authenticate against a remote on its own:
# ~/.git-credentials and ~/.config/gh are not mounted, so the `store` and `gh`
# credential helpers a mounted ~/.gitconfig names find nothing to hand over.
# Whatever this block forwards is therefore the whole of it — which is what
# makes withholding a real boundary and not a nudge, unlike a pre-push hook or
# a pushurl, which anything with a shell can undo, or a deny rule in
# ~/.claude/settings.json, which is on a read-write mount.
#
# Default to forwarding nothing: read the diff on the host and push from there.
# Instances make that painless — they are cloned and --pull'ed by host git, so
# nothing in the normal flow needs a credential inside the container.
#
# The two ways to lift that are not the same size:
#
#   --git     forwards the ssh agent, and is all-or-nothing for the key it
#             holds: the agent signs the handshake and never learns which git
#             command follows, so "fetch but not push" does not exist here.
#   --git-ro  forwards a netrc instead. The split it buys is real but it is not
#             this launcher's doing — it is the token's scope, enforced by the
#             forge. We only decide which credential goes in.
#
# --git is a superset: it forwards the netrc too, when there is one, so that
# https remotes and Go/uv dependencies reach the same repos ssh does. Asking for
# both is still refused — --git-ro is a claim that the sandbox cannot push, and
# --git makes it false, so the pair is much more likely a mistake than a plan.
if [[ $forward_agent -eq 1 && $use_netrc -eq 1 ]]; then
  die "--git and --git-ro contradict each other: --git forwards an agent that can push, and the netrc with it. Pick one."
fi

agent_forwarded=0
if [[ $forward_agent -eq 1 ]]; then
  if [[ -n "${SSH_AUTH_SOCK:-}" && -S "${SSH_AUTH_SOCK}" ]]; then
    mount_flags+=(-v "$SSH_AUTH_SOCK:/ssh-agent")
    auto_env+=(-e SSH_AUTH_SOCK=/ssh-agent)
    agent_forwarded=1
  else
    warn "--git given but \$SSH_AUTH_SOCK is not a live socket on the host — ssh remotes stay unreachable"
  fi
else
  # Without a credential, an https remote would otherwise sit on a username
  # prompt until it is noticed. Fail it instead. This holds under --git-ro too:
  # a host the netrc says nothing about should fail, not wait.
  auto_env+=(-e GIT_TERMINAL_PROMPT=0)
fi

# --git-ro insists on a netrc; --git takes the default one if it is there and
# carries on without it if not.
netrc_path=""
netrc_flag=""
if [[ $use_netrc -eq 1 ]]; then
  netrc_flag=--git-ro
  netrc_path="${netrc_src:-$NETRC_FILE}"
  netrc_path="${netrc_path/#\~/$HOME}"
  [[ -e "$netrc_path" ]] || die "--git-ro: no netrc at $netrc_path. Create it with a token you scoped to reads on the forge:
    machine github.com login x-access-token password <read-only token>
  then chmod 600 it. Elsewhere is fine too: --git-ro=FILE, or \$CLAUDE_SANDBOX_NETRC."
elif [[ $forward_agent -eq 1 && -e "${NETRC_FILE/#\~/$HOME}" ]]; then
  netrc_flag=--git
  netrc_path="${NETRC_FILE/#\~/$HOME}"
fi

if [[ -n "$netrc_path" ]]; then
  [[ -f "$netrc_path" ]] || die "$netrc_flag: $netrc_path is not a regular file"
  netrc_path="$(readlink -f "$netrc_path")"
  grep -qE '(^|[[:space:]])(machine|default)([[:space:]]|$)' "$netrc_path" \
    || die "$netrc_flag: $netrc_path has no 'machine' or 'default' entry, so it is not a netrc"
  # It carries a bearer token in cleartext. curl and ftp refuse a netrc that
  # anyone else can read; match them. The check is advisory only — a non-GNU
  # stat skips it rather than blocking the run.
  netrc_mode="$(stat -c '%a' "$netrc_path" 2>/dev/null || true)"
  [[ -z "$netrc_mode" ]] || (( (8#$netrc_mode & 8#77) == 0 )) \
    || die "$netrc_flag: $netrc_path is mode $netrc_mode and holds a token — chmod 600 it"
  mount_flags+=(-v "$netrc_path:$CONTAINER_HOME/.netrc:ro")

  # Go reads that file by itself: GOAUTH defaults to netrc. git does not, and
  # is pointed at it by credential.helper=netrc-ro in the image's
  # /etc/gitconfig — see git-credential-netrc-ro next to this script.
  #
  # What Go does *not* get for free is which module paths are private. That
  # lives in the host's go env file, which is not among the things mounted, so
  # in here it reads empty and a private path is looked up on
  # proxy.golang.org — which 404s, having first been told the path. Resolve it
  # on the host and forward it, the same way the git identity above is.
  if command -v go >/dev/null 2>&1; then
    gopriv=""; gonoproxy=""; gonosumdb=""
    { read -r gopriv; read -r gonoproxy; read -r gonosumdb; } \
      < <(go env GOPRIVATE GONOPROXY GONOSUMDB 2>/dev/null) || true
    [[ -z "$gopriv" ]]    || auto_env+=(-e "GOPRIVATE=$gopriv")
    [[ -z "$gonoproxy" ]] || auto_env+=(-e "GONOPROXY=$gonoproxy")
    [[ -z "$gonosumdb" ]] || auto_env+=(-e "GONOSUMDB=$gonosumdb")
    if [[ -z "$gopriv$gonoproxy$gonosumdb" && -f "$project_src/go.mod" ]]; then
      warn "$netrc_flag: this is a Go module but GOPRIVATE is unset on the host, so a"
      warn "  private dependency will be looked up on proxy.golang.org and fail. Fix it"
      warn "  once with: go env -w GOPRIVATE='github.com/acme/*'  (or pass -e GOPRIVATE=...)"
    fi
  fi
  if [[ $use_netrc -eq 1 ]]; then
    info "--git-ro: forwarding $netrc_path — the sandbox gets exactly what that token is scoped for"
  else
    info "--git: forwarding $netrc_path alongside the ssh agent"
  fi
elif [[ $forward_agent -eq 0 && -n "${SSH_AUTH_SOCK:-}" && -S "${SSH_AUTH_SOCK}" ]]; then
  info "ssh agent withheld: fetch and push are unavailable in here (--git forwards it, --git-ro forwards a read-only token)"
fi

# --ssh-hosts: make the listed hosts usable in here. ~/.ssh/config is still not
# mounted — a minimal one is generated from what `ssh -G` resolves on the host,
# so aliases and per-host users and ports carry over without ProxyJump hosts or
# key paths that mean nothing in the container.
#
# Identity files are the sensitive part. They are loaded into a dedicated agent
# started here, holding only the keys of the listed hosts; its socket is what
# gets forwarded. The private keys are never mounted, so the sandbox can use
# them but not read them, and the host's own agent stays withheld. Each host's
# stanza names the public keys of its own identity files with IdentitiesOnly, so
# a host is offered only the keys that ssh would have offered it on the host.
#
# The agent has to be killed when the container exits, which the final exec
# would prevent — so in this case docker runs as a child instead.
ssh_dir=""
ssh_agent_pid=""
declare -a ssh_id_hosts=() ssh_plain_hosts=() ssh_id_paths=()
cleanup_ssh() {
  [[ -z "$ssh_agent_pid" ]] || kill "$ssh_agent_pid" 2>/dev/null || true
  [[ -z "$ssh_dir" ]] || rm -rf "$ssh_dir"
}
if [[ ${#ssh_hosts[@]} -gt 0 ]]; then
  [[ $forward_agent -eq 0 ]] || \
    die "--ssh-hosts and --git contradict each other: --git forwards your whole agent, --ssh-hosts a dedicated one holding only the listed hosts' keys. Pick one."
  [[ $use_netrc -eq 0 ]] || \
    warn "--git-ro with --ssh-hosts: an ssh identity can push, so the sandbox is no longer read-only"
  command -v ssh >/dev/null 2>&1 || die "--ssh-hosts needs ssh on the host"
  ssh_dir="$(mktemp -d "${XDG_RUNTIME_DIR:-/tmp}/claude-sandbox-ssh.XXXXXX")"
  trap cleanup_ssh EXIT
  APP_KEEP_PARENT=1   # the dedicated agent has to be killed after the container exits
  trap 'exit 143' TERM HUP
  mkdir "$ssh_dir/ids"
  ssh_cfg="$ssh_dir/config"; : > "$ssh_cfg"; chmod 600 "$ssh_cfg"
  ssh_sock="$ssh_dir/agent.sock"
  declare -A seen_host=() key_index=()
  for h in "${ssh_hosts[@]}"; do
    [[ -z "${seen_host[$h]:-}" ]] || continue
    seen_host[$h]=1
    resolved="$(ssh -G "$h" 2>/dev/null)" || die "--ssh-hosts: 'ssh -G $h' failed"
    hn=""; hu=""; hp=""; declare -a hid=()
    while read -r k v; do
      case "$k" in
        hostname) hn="$v" ;;
        user)     hu="$v" ;;
        port)     hp="$v" ;;
        identityfile)
          f="${v/#\~/$HOME}"
          [[ -f "$f" ]] && hid+=("$(readlink -f "$f")") ;;
        proxyjump|proxycommand)
          [[ "$v" == none ]] || warn "--ssh-hosts: $h uses $k, which does not exist in the sandbox — ignored" ;;
      esac
    done <<< "$resolved"
    [[ -n "$hn" ]] || die "--ssh-hosts: could not resolve a hostname for $h"
    kh="$hn"; [[ "$hp" == 22 || -z "$hp" ]] || kh="[$hn]:$hp"
    ssh-keygen -F "$kh" -f "$HOME/.ssh/known_hosts" >/dev/null 2>&1 || \
      warn "--ssh-hosts: $h ($kh) is not in ~/.ssh/known_hosts — connect once on the host first"
    {
      printf 'Host %s\n  HostName %s\n' "$h" "$hn"
      [[ -z "$hu" ]] || printf '  User %s\n' "$hu"
      [[ -z "$hp" ]] || printf '  Port %s\n' "$hp"
      printf '  StrictHostKeyChecking yes\n'
      [[ ${#hid[@]} -eq 0 ]] || printf '  IdentitiesOnly yes\n'
    } >> "$ssh_cfg"
    for f in ${hid[@]+"${hid[@]}"}; do
      if [[ -z "${key_index[$f]:-}" ]]; then
        if [[ -z "$ssh_agent_pid" ]]; then
          agent_out="$(ssh-agent -s -a "$ssh_sock")" || die "--ssh-hosts: could not start ssh-agent"
          ssh_agent_pid="$(sed -n 's/^SSH_AGENT_PID=\([0-9][0-9]*\);.*/\1/p' <<< "$agent_out")"
        fi
        SSH_AUTH_SOCK="$ssh_sock" ssh-add -L > "$ssh_dir/before" 2>/dev/null || true
        SSH_AUTH_SOCK="$ssh_sock" ssh-add "$f" || die "--ssh-hosts: could not load identity $f for $h"
        pub="$(SSH_AUTH_SOCK="$ssh_sock" ssh-add -L | grep -vxFf "$ssh_dir/before" | head -n1)"
        [[ -n "$pub" ]] || die "--ssh-hosts: $f was loaded but its public key is not in the agent"
        key_index[$f]=$(( ${#key_index[@]} + 1 ))
        ssh_id_paths+=("$f")
        printf '%s\n' "$pub" > "$ssh_dir/ids/${key_index[$f]}.pub"
      fi
      printf '  IdentityFile %s/.ssh/ids/%s.pub\n' "$CONTAINER_HOME" "${key_index[$f]}" >> "$ssh_cfg"
    done
    if [[ ${#hid[@]} -gt 0 ]]; then ssh_id_hosts+=("$h"); else ssh_plain_hosts+=("$h"); fi
    unset hid
  done
  mount_flags+=(-v "$ssh_cfg:$CONTAINER_HOME/.ssh/config:ro")
  mount_flags+=(-v "$ssh_dir/ids:$CONTAINER_HOME/.ssh/ids:ro")
  if [[ -n "$ssh_agent_pid" ]]; then
    mount_flags+=(-v "$ssh_sock:/ssh-agent")
    auto_env+=(-e SSH_AUTH_SOCK=/ssh-agent)
    info "--ssh-hosts: dedicated agent holds ${#key_index[@]} key(s) for ${ssh_id_hosts[*]}; key files are not mounted"
  fi
fi

# buildah and podman run rootless: each starts by entering a user namespace
# (newuidmap, the image's /etc/subuid range) and then mounts image layers
# inside it. Docker's defaults refuse both steps, so --containers turns three of
# them off, and leaves them on otherwise:
#
#   seccomp=unconfined      the default profile gates unshare(2) and mount(2)
#                           on CAP_SYS_ADMIN, which this container never has.
#                           It is all-or-nothing: a profile is an allowlist, so
#                           the alternative is shipping a copy of Docker's.
#   apparmor=unconfined     docker-default denies mount outright. Ignored on a
#                           host without AppArmor; so is label=disable without
#                           SELinux.
#   systempaths=unconfined  `podman run` mounts a fresh /proc for its pid
#                           namespace, and the kernel refuses that while
#                           Docker's masks sit over parts of this one.
#
# None of that is a capability: the container user is still uid $HOST_UID with
# an empty capability set, and nothing it starts is root outside its user
# namespace. What does grow is the kernel surface it can reach — a process that
# is root in its own namespace gets at code paths an unprivileged one cannot —
# which is why this is a flag and not the default.
#
# Image storage goes on an anonymous volume: overlay cannot use the container's
# own overlayfs root as an upper layer, and --rm deletes the volume with the
# container, so pulled and built images go the same way as everything else.
if [[ $containers -eq 1 ]]; then
  security_flags+=(
    --security-opt seccomp=unconfined
    --security-opt apparmor=unconfined
    --security-opt label=disable
    --security-opt systempaths=unconfined
  )
  mount_flags+=(-v "$CONTAINER_HOME/.local/share/containers")
else
  # Nothing in the default sandbox needs a capability or a setuid binary, so
  # take both away. --containers cannot: newuidmap is setuid root.
  security_flags+=(--cap-drop ALL --security-opt no-new-privileges)
fi
# What the session can reach, for claude-sandbox-statusline. Tags describe what
# was forwarded, not what was asked for: --git with a dead agent socket but a
# netrc can only do what the netrc allows, so it reads git-ro.
declare -a sandbox_tags=()
if [[ $agent_forwarded -eq 1 ]]; then
  sandbox_tags+=(git)
else
  [[ -z "$netrc_path" ]] || sandbox_tags+=(git-ro)
  # Tags are whitespace-separated for the statusline, so keep paths to one word.
  if [[ ${#ssh_hosts[@]} -gt 0 ]]; then
    sandbox_tags+=("ssh($(IFS=,; printf '%s' "${!seen_host[*]}"))")
  fi
  if [[ ${#ssh_id_paths[@]} -gt 0 ]]; then
    ids="$(IFS=,; printf '%s' "${ssh_id_paths[*]/#$HOME/\~}")"
    sandbox_tags+=("identities(${ids//[[:space:]]/_})")
  fi
  [[ -n "$netrc_path" || ${#ssh_id_hosts[@]} -gt 0 ]] || sandbox_tags+=(no-git)
fi
[[ $containers -eq 0 ]] || sandbox_tags+=(containers)
[[ $yolo -eq 0 ]]       || sandbox_tags+=(yolo)

# --- command ---------------------------------------------------------------
declare -a cmd=()
if [[ $use_shell -eq 1 ]]; then
  cmd=(bash -l)
else
  # --settings rather than the mounted ~/.claude/settings.json, which the host's
  # own claude reads too. The script runs a statusLine of yours after its own.
  cmd=(claude --settings '{"statusLine":{"type":"command","command":"claude-sandbox-statusline"}}')
  [[ $yolo -eq 1 ]] && cmd+=(--dangerously-skip-permissions)
  cmd+=(${add_dir_args[@]+"${add_dir_args[@]}"})
  cmd+=(${app_args[@]+"${app_args[@]}"})
fi

APP_WORKDIR="$PROJECT_ROOT/$workdir_name"
APP_NAME="claude-sandbox-$workdir_name"
