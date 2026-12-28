#!/usr/bin/env bash
# Regenerate seccomp.json: the same profile as Firefox's (docker's default plus unshare, clone and
# chroot), which Chromium's user-namespace sandbox needs for the same reasons. See
# apps/firefox/update-seccomp.sh. usage: update-seccomp.sh [DEFAULT_JSON]
set -euo pipefail
here="$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")"
exec "$here/../firefox/update-seccomp.sh" "${1:-}" "$here"
