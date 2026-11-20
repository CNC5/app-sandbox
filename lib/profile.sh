# Profiles: the persistent config of an app, by name. Sourced by sandbox.
# Needs die/warn/info, $APP, $STATE_ROOT, $CONTAINER_HOME, $NET, $exit_city/$exit_tz and the
# APP_PROFILE / APP_PROFILE_EXCLUSIVE settings from app.sh.
#
# A profile is $STATE_ROOT/profiles/<app>/<name>/ holding the app's entries (APP_PROFILE: dir:REL or
# file:REL[:SEED], REL relative to the container's home), each bind-mounted read-write at
# $CONTAINER_HOME/REL. It is bound to the exit city of its first run; the record lives in
# $STATE_ROOT/bindings/<app>/<name>, outside the profile, so the sandbox cannot rewrite it.

PROFILE_ROOT="$STATE_ROOT/profiles/$APP"
BIND_ROOT="$STATE_ROOT/bindings/$APP"
need_bind=0

# The entries as container paths, for --help: ~/.claude/ ~/.claude.json
profile_entries() {
  local ent kind rel out=""
  for ent in "${APP_PROFILE[@]}"; do
    kind="${ent%%:*}"; rel="${ent#*:}"; rel="${rel%%:*}"
    out+=" ~/$rel"; [[ "$kind" != dir ]] || out+=/
  done
  printf '%s' "${out# }"
}

# City a profile is bound to, or empty.
profile_city() {
  local f="$BIND_ROOT/$1" k v city=""
  [[ -f "$f" ]] || return 0
  while IFS='=' read -r k v; do [[ "$k" != city ]] || city="$v"; done < "$f"
  printf '%s' "$city"
}

list_profiles() {
  local d name city
  info "profiles in $PROFILE_ROOT"
  shopt -s nullglob
  for d in "$PROFILE_ROOT"/*/; do
    d="${d%/}"; name="${d##*/}"
    city="$(profile_city "$name")"
    printf '%-20s %s\n' "$name" "${city:-unbound}"
  done
}

# Refuse a profile bound to another city than the one we exit from. Without an exit city there is
# nothing to compare, so a bound profile is refused too — except offline, where nothing can leak.
check_profile_binding() {
  local bound
  bound="$(profile_city "$profile_name")"
  if [[ -z "$exit_city" ]]; then
    [[ -z "$bound" || "$NET" == none ]] || \
      die "profile $profile_name is bound to $bound, but no exit city was checked — refusing. Run with the exit-IP check on."
    return 0
  fi
  if [[ -n "$bound" && $rebind -eq 0 ]]; then
    [[ "${bound,,}" == "${exit_city,,}" ]] || \
      die "profile $profile_name is bound to $bound, but the exit city is $exit_city — refusing. Use --rebind to bind it to $exit_city."
  elif [[ -z "$bound" || "${bound,,}" != "${exit_city,,}" ]]; then
    need_bind=1
  fi
}

# Create the profile and its entries and mount them. Bind-mounting a missing source makes docker
# create a directory, which would break a file entry, so every entry exists with its type first.
prepare_profile() {
  local ent kind rel seed path running
  PROFILE_DIR="$PROFILE_ROOT/$profile_name"
  if [[ ! -d "$PROFILE_DIR" ]]; then
    ( umask 077; mkdir -p "$PROFILE_DIR" )
    info "new profile $profile_name for $APP in $PROFILE_DIR"
  fi
  for ent in "${APP_PROFILE[@]}"; do
    kind="${ent%%:*}"; rel="${ent#*:}"; seed=""
    if [[ "$kind" == file && "$rel" == *:* ]]; then seed="${rel#*:}"; rel="${rel%%:*}"; fi
    path="$PROFILE_DIR/$rel"
    case "$kind" in
      dir)
        ( umask 077; mkdir -p "$path" )
        [[ -d "$path" ]] || die "profile entry $path exists but is not a directory" ;;
      file)
        [[ -e "$path" ]] || ( umask 077; mkdir -p "$(dirname "$path")"; printf '%s\n' "$seed" > "$path" )
        [[ -f "$path" ]] || die "profile entry $path exists but is not a regular file" ;;
      *) die "app $APP: bad APP_PROFILE entry '$ent'" ;;
    esac
    mount_flags+=(-v "$path:$CONTAINER_HOME/$rel")
  done
  if [[ $APP_PROFILE_EXCLUSIVE -eq 1 ]]; then
    running="$(docker ps --filter "label=sandbox.app=$APP" --filter "label=sandbox.profile=$profile_name" \
                 --format '{{.Names}}' 2>/dev/null || true)"
    [[ -z "$running" ]] || die "profile $profile_name is already open in $running"
  fi
  sandbox_tags+=("profile:$profile_name")
}

# Last, so a refusal anywhere before the run never leaves a profile bound to a city it did not run from.
bind_profile() {
  [[ $need_bind -eq 1 ]] || return 0
  ( umask 077; mkdir -p "$BIND_ROOT"
    printf 'path=%s\ncity=%s\ntz=%s\n' "$PROFILE_DIR" "$exit_city" "$exit_tz" > "$BIND_ROOT/$profile_name" )
  info "profile $profile_name is now bound to $exit_city"
}
