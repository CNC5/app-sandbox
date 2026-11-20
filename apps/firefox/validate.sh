# firefox app: the seal is not optional.
# Sourced at top level by sandbox right after argument parsing.

[[ $ip_check -eq 1 ]]       || die "firefox: --no-ip-check is not available, the seal is the point of this app"
[[ $bridge_attached -eq 1 ]] || die "firefox: it runs on the host bridge only; --no-bridge and --net are not available"
for a in ${docker_extra[@]+"${docker_extra[@]}"}; do
  case "$a" in
    --network|--network=*|--net|--net=*) die "firefox: --docker-arg $a would replace the sealed network" ;;
  esac
done
[[ $seccomp_unconfined -eq 0 || $no_content_sandbox -eq 0 ]] || die "firefox: --seccomp-unconfined and --no-content-sandbox are alternatives, pick one"
