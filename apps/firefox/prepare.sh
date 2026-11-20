# firefox app: resolve and bind the profile, wire up Wayland, and build the firefox command line.
# Sourced at top level by sandbox, after the seal checks, so $exit_city and $exit_tz are known.

# --- profile ---------------------------------------------------------------
if [[ -n "$profile_dir" ]]; then
  profile_dir="${profile_dir/#\~/$HOME}"
  [[ -d "$profile_dir" ]] || die "--profile-dir: $profile_dir is not a directory"
  profile_path="$(readlink -f "$profile_dir")"
  case "$profile_path" in
    /|"$(readlink -f "$HOME")"|"$(readlink -f "$HOME")/.mozilla"|"$(readlink -f "$HOME")/.mozilla/firefox")
      die "--profile-dir: $profile_path is not a profile, it holds everything else too" ;;
  esac
  profile_label="dir:$(basename "$profile_path")"
else
  profile_path="$FF_ROOT/profiles/$profile_name"
  ( umask 077; mkdir -p "$profile_path" )
  profile_path="$(readlink -f "$profile_path")"
  profile_label="$profile_name"
fi
profile_key="$(printf '%s' "$profile_path" | sha256sum | cut -c1-16)"

# One run per profile. Our own containers are found by name; a host Firefox leaves a `lock`
# symlink naming host+pid, and a stale one (dead pid, or from a container) is Firefox's to clean up.
running="$(docker ps --filter "name=^claude-sandbox-firefox-$profile_key-" --format '{{.Names}}' 2>/dev/null || true)"
[[ -z "$running" ]] || die "profile $profile_path is already open in $running"
if [[ -L "$profile_path/lock" ]]; then
  lock="$(readlink "$profile_path/lock")"
  if [[ "${lock%+*}" == "$(hostname)" ]] && kill -0 "${lock##*+}" 2>/dev/null; then
    die "profile $profile_path is open in a Firefox on this host (pid ${lock##*+})"
  fi
fi

# --- binding to the exit city -----------------------------------------------
# Records live outside the profile, so --profile-dir never gets a stray file in a host profile.
bind_file="$FF_ROOT/bindings/$profile_key"
need_bind=0
if [[ -f "$bind_file" && $rebind -eq 0 ]]; then
  bound_city=""
  while IFS='=' read -r k v; do [[ "$k" != city ]] || bound_city="$v"; done < "$bind_file"
  [[ "${bound_city,,}" == "${exit_city,,}" ]] || \
    die "profile $profile_path is bound to $bound_city, but the exit city is $exit_city — refusing. Use --rebind to bind it to $exit_city."
else
  need_bind=1
fi

# Firefox may rewrite a profile in place; say so once for a directory that is not ours.
[[ -z "$profile_dir" ]] || warn "--profile-dir: Firefox may upgrade $profile_path in place; a host Firefox older than the sandbox's can refuse it afterwards"

# Prefs are default-branch ones from the image's defaults/pref/, not a user.js in the profile.
mount_flags+=(-v "$profile_path:$CONTAINER_HOME/profile")
mount_flags+=(-v "$APP_DIR/sandbox-prefs.js:/usr/lib/firefox-esr/defaults/pref/zz-sandbox.js:ro")
sandbox_tags+=(fp:fpp)
if [[ -n "$fonts_dir" ]]; then
  fonts_dir="${fonts_dir/#\~/$HOME}"
  [[ -d "$fonts_dir" ]] || die "--fonts-dir: $fonts_dir is not a directory"
  mount_flags+=(-v "$(readlink -f "$fonts_dir"):/usr/share/fonts/windows:ro")
  sandbox_tags+=(fonts:own)
fi

# --- display ----------------------------------------------------------------
wl="${WAYLAND_DISPLAY:-wayland-0}"
[[ "$wl" == /* ]] || wl="${XDG_RUNTIME_DIR:-/run/user/$HOST_UID}/$wl"
[[ -S "$wl" ]] || die "firefox: no Wayland socket at $wl — is \$WAYLAND_DISPLAY set?"
CRUN="/run/user/$HOST_UID"
mount_flags+=(-v "$wl:$CRUN/wayland-0")
auto_env+=(-e XDG_RUNTIME_DIR="$CRUN" -e WAYLAND_DISPLAY=wayland-0 -e MOZ_ENABLE_WAYLAND=1)
sandbox_tags+=(firefox "profile:${profile_label//[[:space:]]/_}" display:wayland)

# --- devices ----------------------------------------------------------------
if [[ $use_gpu -eq 1 ]]; then
  [[ -d /dev/dri ]] || die "--gpu: no /dev/dri on this host"
  security_flags+=(--device /dev/dri)
  declare -A gids=()
  for d in /dev/dri/*; do [[ -c "$d" ]] && gids[$(stat -c %g "$d")]=1; done
  for g in "${!gids[@]}"; do security_flags+=(--group-add "$g"); done
  sandbox_tags+=(gpu)
fi
if [[ $use_audio -eq 1 ]]; then
  pa="${XDG_RUNTIME_DIR:-/run/user/$HOST_UID}/pulse/native"
  [[ -S "$pa" ]] || die "--audio: no pulse socket at $pa"
  mount_flags+=(-v "$pa:$CRUN/pulse/native")
  auto_env+=(-e "PULSE_SERVER=unix:$CRUN/pulse/native")
  sandbox_tags+=(audio)
fi

# --- hardening --------------------------------------------------------------
# No capabilities, and the home directory is a tmpfs: only the profile outlives the container.
# Firefox's content sandbox needs user namespaces, which docker's default seccomp profile refuses
# (unshare, clone with CLONE_NEW* flags, chroot). The bundled profile is that default plus exactly
# those three; mount, setns, bpf and the rest stay denied and AppArmor stays on.
# --seccomp-unconfined drops both profiles instead, --no-content-sandbox keeps docker's default and
# turns the sandbox off.
security_flags+=(--cap-drop ALL --security-opt no-new-privileges --shm-size 2g
  --tmpfs "$CONTAINER_HOME:rw,mode=0700,uid=$HOST_UID,gid=$HOST_GID"
  --tmpfs "/tmp:rw,mode=1777"
  --tmpfs "$CRUN:rw,mode=0700,uid=$HOST_UID,gid=$HOST_GID")
if [[ $seccomp_unconfined -eq 1 ]]; then
  security_flags+=(--security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt label=disable)
  sandbox_tags+=(ff-sandbox:seccomp-unconfined)
elif [[ $no_content_sandbox -eq 1 ]]; then
  auto_env+=(-e MOZ_DISABLE_CONTENT_SANDBOX=1)
  sandbox_tags+=(ff-sandbox:off)
else
  [[ -f "$APP_DIR/seccomp.json" ]] || die "firefox: $APP_DIR/seccomp.json is missing — run $APP_DIR/update-seccomp.sh"
  security_flags+=(--security-opt "seccomp=$APP_DIR/seccomp.json")
  sandbox_tags+=(ff-sandbox:seccomp)
fi

# --- command ----------------------------------------------------------------
cmd=(firefox --no-remote --profile "$CONTAINER_HOME/profile")
cmd+=(${app_args[@]+"${app_args[@]}"})
APP_NAME="claude-sandbox-firefox-$profile_key"
APP_WORKDIR="$CONTAINER_HOME"
APP_ANNOUNCE=1

# Last, so a refusal above never leaves a profile bound to a city it did not run from.
if [[ $need_bind -eq 1 ]]; then
  ( umask 077; mkdir -p "$FF_ROOT/bindings"
    printf 'path=%s\ncity=%s\ntz=%s\n' "$profile_path" "$exit_city" "$exit_tz" > "$bind_file" )
  info "profile $profile_path is now bound to $exit_city"
fi
