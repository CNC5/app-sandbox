# firefox app for sandbox: Firefox in an ephemeral container, under the seal.
#
# The seal is mandatory here (see validate.sh): there is no --no-ip-check, --no-bridge or --net.
# The display is the host's Wayland compositor; the profile is a directory bind-mounted at
# /home/claude/profile, either one of the sandbox's own (--profile NAME) or any host directory
# (--profile-dir PATH). A profile is bound to the exit city it was first used from.

IMAGE="${CLAUDE_SANDBOX_FIREFOX_IMAGE:-claude-sandbox-firefox:latest}"
FF_ROOT="${CLAUDE_SANDBOX_FIREFOX_ROOT:-$STATE_ROOT/firefox}"
# 0 builds the image without Microsoft's core fonts (see the Dockerfile).
APP_BUILD_ARGS=(--build-arg "MSCOREFONTS=${CLAUDE_SANDBOX_MSCOREFONTS:-1}")

profile_name=default
profile_dir=""      # --profile-dir: a host directory used as the profile as it is
rebind=0            # --rebind: accept the current exit city for a profile bound to another
list_profiles=0
use_gpu=0
use_audio=0
fonts_dir=""        # --fonts-dir: Windows fonts you own, mounted read-only
seccomp_unconfined=0
no_content_sandbox=0

app_usage() {
  cat <<EOT
Usage: $PROG [sandbox options] [firefox args...]

Runs Firefox in an ephemeral Docker container under the seal: attached to the host bridge, started
only if the exit IP is on the allowlist and geolocates to its city, TZ set from that city. The seal
cannot be switched off for this app.

Sandbox options:
      --profile NAME      Use the sandbox's own profile NAME (default: default), kept in
                          $FF_ROOT/profiles/NAME.
      --profile-dir DIR   Use the host directory DIR as the profile, read-write. Firefox may upgrade
                          it in place, so a host Firefox older than the sandbox's may refuse it.
      --rebind            A profile is bound to the exit city of its first run and refused from any
                          other. Re-bind it to the current one.
      --list-profiles     List bound profiles and their cities, and exit.
      --fonts-dir DIR     Mount DIR (fonts from a Windows install you own: Segoe UI, Calibri, ...)
                          read-only for fontconfig. Pages see the fonts that are installed, so
                          this is what makes the font set look like Windows' beyond the core fonts.
      --gpu               Pass /dev/dri through.
      --audio             Pass the host's pulse/pipewire-pulse socket through.
      --seccomp-unconfined
                          Run without docker's seccomp and AppArmor profiles instead of the
                          bundled one, for a host where that profile is not enough.
      --no-content-sandbox
                          Switch Firefox's content sandbox off and keep docker's default seccomp
                          profile. The container is then the only boundary around a renderer.
EOT
  core_usage_options
  cat <<EOT

Firefox's content sandbox runs, under apps/firefox/seccomp.json: docker's default seccomp profile
plus unshare, clone and chroot, with AppArmor on and no capabilities. Regenerate it with
apps/firefox/update-seccomp.sh.

The display is the host's Wayland compositor (\$WAYLAND_DISPLAY): a client of it can see and
influence other windows to the extent your compositor allows. Everything after -- goes to firefox.

Environment:
  CLAUDE_SANDBOX_FIREFOX_IMAGE (default: $IMAGE)
  CLAUDE_SANDBOX_FIREFOX_ROOT (default: $FF_ROOT)
  CLAUDE_SANDBOX_MSCOREFONTS (build: 1 downloads Microsoft's core fonts under their EULA, 0 skips)
EOT
  core_usage_env
}

app_parse_arg() {
  APP_SHIFT=1
  case "$1" in
    --profile)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      profile_name="$2"; APP_SHIFT=2 ;;
    --profile=*)     profile_name="${1#*=}" ;;
    --profile-dir)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      profile_dir="$2"; APP_SHIFT=2 ;;
    --profile-dir=*) profile_dir="${1#*=}" ;;
    --fonts-dir)
      [[ $# -ge 2 ]] || die "$1 requires an argument"
      fonts_dir="$2"; APP_SHIFT=2 ;;
    --fonts-dir=*)   fonts_dir="${1#*=}" ;;
    --rebind)        rebind=1 ;;
    --list-profiles) list_profiles=1 ;;
    --gpu)           use_gpu=1 ;;
    --audio)         use_audio=1 ;;
    --seccomp-unconfined) seccomp_unconfined=1 ;;
    --no-content-sandbox) no_content_sandbox=1 ;;
    *)               app_args+=("$1") ;;
  esac
}
