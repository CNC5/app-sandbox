# claude-code app: refuse inconsistent instance options before anything touches docker.
# Sourced at top level by sandbox right after argument parsing.

# --- repo instances --------------------------------------------------------
# A repo instance is a persistent host directory holding a clone, bind-mounted
# at /projects/<id>. It replaces the $PWD mount entirely: the clone *is* the
# project. The id is the session-history key, so it is derived from the repo
# name and not from a hash — you have to be able to predict it.
#
# All of this is cheap and network-free, so a typo fails instantly.
if [[ $do_list -eq 1 ]]; then list_instances; exit 0; fi
if [[ -n "$rm_instance" ]]; then remove_instance "$rm_instance"; exit 0; fi

if [[ -n "$repo_url" || -n "$instance_id" ]]; then
  [[ -z "$workdir_name" ]] || \
    die "-w/--workdir names the \$PWD mount, which a repo instance replaces; use '$PROG <url> <id>' or -i ID"
  if [[ -z "$instance_id" ]]; then
    # sanitize()'s generic 'project' fallback is wrong here: it would silently
    # pool unrelated repos into one instance.
    raw_name="$(repo_name_from_url "$repo_url")"
    [[ "$raw_name" == *[A-Za-z0-9]* ]] || \
      die "cannot derive an instance name from '$repo_url' — give one: $PROG <url> <id>"
    instance_id="$(sanitize "$raw_name")"
    is_plausible_id "$instance_id" || \
      die "derived instance name '$instance_id' is not usable — give one: $PROG <url> <id>"
  fi
  instance_dir="$INSTANCE_ROOT/$instance_id"
  if [[ -z "$repo_url" ]] && ! instance_exists "$instance_id"; then
    die "no instance '$instance_id' in $INSTANCE_ROOT — see '$PROG --list-instances', or give a repo URL to create it"
  fi
else
  [[ $do_pull -eq 0 ]]    || die "--pull only applies to a repo instance"
  [[ -z "$repo_branch" ]] || die "--branch only applies to a repo instance"
  [[ $force -eq 0 ]]      || die "--force only applies to --rm-instance"
fi
