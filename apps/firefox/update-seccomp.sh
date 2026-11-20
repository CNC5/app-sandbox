#!/usr/bin/env bash
# Regenerate seccomp.json: docker's default profile (moby/profiles) plus the three syscalls Firefox's
# content sandbox needs without CAP_SYS_ADMIN, which the container never has:
#
#   unshare, clone   create the user/pid/net/ipc namespaces a content process lives in. The default
#                    profile lets clone through only without CLONE_NEW* flags, and refuses unshare.
#   chroot           empties the filesystem view from inside that user namespace.
#
# mount, setns, bpf, perf_event_open, ... stay denied, so a process that has made a user namespace
# is still root over nothing it could use them on. Capabilities stay dropped and AppArmor stays on;
# only the syscall allowlist grows.
#
# usage: update-seccomp.sh [DEFAULT_JSON]    (default: fetched from the moby/profiles main branch)
set -euo pipefail
here="$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")"
src="${1:-}"
if [[ -z "$src" ]]; then
  src="$(mktemp)"; trap 'rm -f "$src"' EXIT
  curl -fsSL -o "$src" https://raw.githubusercontent.com/moby/profiles/main/seccomp/default.json
fi
# An allowlist profile is the whole point; never build on one that allows by default.
jq -e '.defaultAction == "SCMP_ACT_ERRNO" and (.syscalls | length) > 0' "$src" >/dev/null \
  || { echo "update-seccomp: $src is not an allowlist seccomp profile" >&2; exit 1; }
jq '.syscalls += [{"names": ["clone", "unshare", "chroot"], "action": "SCMP_ACT_ALLOW"}]' "$src" \
  > "$here/seccomp.json.new"
mv "$here/seccomp.json.new" "$here/seccomp.json"
echo "wrote $here/seccomp.json"
