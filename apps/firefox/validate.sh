# firefox app: the seal is not optional, and listing profiles needs nothing from docker.
# Sourced at top level by sandbox right after argument parsing.

if [[ $list_profiles -eq 1 ]]; then
  info "bound profiles in $FF_ROOT/bindings"
  shopt -s nullglob
  for f in "$FF_ROOT"/bindings/*; do
    path=""; city=""
    while IFS='=' read -r k v; do
      case "$k" in path) path="$v" ;; city) city="$v" ;; esac
    done < "$f"
    printf '%-20s %s\n' "${city:-?}" "$path"
  done
  exit 0
fi

[[ $ip_check -eq 1 ]]       || die "firefox: --no-ip-check is not available, the seal is the point of this app"
[[ $bridge_attached -eq 1 ]] || die "firefox: it runs on the host bridge only; --no-bridge and --net are not available"
for a in ${docker_extra[@]+"${docker_extra[@]}"}; do
  case "$a" in
    --network|--network=*|--net|--net=*) die "firefox: --docker-arg $a would replace the sealed network" ;;
  esac
done
[[ "$profile_name" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]] || die "not a usable profile name: $profile_name"
[[ $seccomp_unconfined -eq 0 || $no_content_sandbox -eq 0 ]] || die "firefox: --seccomp-unconfined and --no-content-sandbox are alternatives, pick one"
