# Claude Code sandbox image.
#
# One image serves every user: it has no user of its own. The launcher runs it
# with --user set to the caller's uid:gid, so files written into bind-mounted
# projects stay theirs, and mounts a generated /etc/passwd and /etc/group naming
# that uid `sandbox`, with home /home/sandbox.
#   docker build -t app-sandbox-claude-code:latest .
# The `sandbox` launcher does this for you.
#
# One step per layer, so a failed build resumes at the step that failed rather
# than at the start of a long script: every download, every apt group, every
# install is its own RUN. Each tarball is fetched in a stage of its own (they
# build in parallel and none of them reaches the image); there a download and
# its checksum check share a layer, so a corrupt download is never cached as a
# checkpoint to resume from. The apt lists live in a cache mount rather than in
# any layer, which lets every apt group run its own `apt-get update` cheaply.
# Needs BuildKit (docker's default builder) or buildah, for TARGETARCH and the
# cache mounts.

ARG GO_VERSION=1.27.1
ARG NODE_VERSION=24.21.0
ARG UV_VERSION=0.12.20
ARG GH_VERSION=2.101.0
ARG CLAUDE_VERSION=stable

# --- helpers ---------------------------------------------------------------
# The credential helper and the status line are Go programs (helpers/), built
# here so that neither the source nor a second toolchain ends up in the image.
FROM golang:${GO_VERSION}-trixie AS helpers
WORKDIR /src
COPY helpers/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./...

# --- fetch: what the download stages below start from ----------------------
FROM debian:trixie-slim AS fetch
ARG TARGETARCH
RUN case "${TARGETARCH}" in \
      amd64|arm64) ;; \
      *) echo "unsupported architecture: ${TARGETARCH}" >&2; exit 1 ;; \
    esac
RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl jq xz-utils
# Every download below retries a dropped connection rather than failing the
# build on it; plain --retry leaves out resets and refused connections.
RUN printf '%s\n' 'retry = 5' 'retry-delay = 2' 'retry-all-errors' > /root/.curlrc
WORKDIR /dl

# --- Node.js (official tarball, current LTS) -------------------------------
FROM fetch AS node
ARG NODE_VERSION
ARG TARGETARCH
RUN case "${TARGETARCH}" in amd64) a=x64 ;; arm64) a=arm64 ;; esac; \
    echo "node-v${NODE_VERSION}-linux-${a}.tar.xz" > name
RUN curl -fsSL -o SHASUMS256.txt "https://nodejs.org/dist/v${NODE_VERSION}/SHASUMS256.txt"
RUN curl -fsSL -o "$(cat name)" "https://nodejs.org/dist/v${NODE_VERSION}/$(cat name)" \
 && grep " $(cat name)\$" SHASUMS256.txt | sha256sum -c -
RUN mkdir /out \
 && tar -xJf "$(cat name)" -C /out --strip-components=1 \
      --exclude CHANGELOG.md --exclude LICENSE --exclude README.md

# --- Go (official tarball) -------------------------------------------------
FROM fetch AS go
ARG GO_VERSION
ARG TARGETARCH
RUN echo "go${GO_VERSION}.linux-${TARGETARCH}.tar.gz" > name
RUN curl -fsSL "https://go.dev/dl/?mode=json&include=all" \
      | jq -er --arg f "$(cat name)" '[.[].files[] | select(.filename == $f)][0].sha256' > sha256
RUN curl -fsSL -o "$(cat name)" "https://go.dev/dl/$(cat name)" \
 && echo "$(cat sha256)  $(cat name)" | sha256sum -c -
RUN mkdir /out && tar -xzf "$(cat name)" -C /out

# --- uv (release tarball) --------------------------------------------------
FROM fetch AS uv
ARG UV_VERSION
ARG TARGETARCH
RUN case "${TARGETARCH}" in amd64) a=x86_64 ;; arm64) a=aarch64 ;; esac; \
    echo "uv-${a}-unknown-linux-gnu" > name
RUN curl -fsSL -o sha256 \
      "https://github.com/astral-sh/uv/releases/download/${UV_VERSION}/$(cat name).tar.gz.sha256"
RUN curl -fsSL -o "$(cat name).tar.gz" \
      "https://github.com/astral-sh/uv/releases/download/${UV_VERSION}/$(cat name).tar.gz" \
 && grep " $(cat name).tar.gz\$" sha256 | sha256sum -c -
RUN mkdir /out && tar -xzf "$(cat name).tar.gz" -C /out --strip-components=1

# --- GitHub CLI (release tarball) ------------------------------------------
FROM fetch AS gh
ARG GH_VERSION
ARG TARGETARCH
RUN echo "gh_${GH_VERSION}_linux_${TARGETARCH}" > name
RUN curl -fsSL -o checksums.txt \
      "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_checksums.txt"
RUN curl -fsSL -o "$(cat name).tar.gz" \
      "https://github.com/cli/cli/releases/download/v${GH_VERSION}/$(cat name).tar.gz" \
 && grep " $(cat name).tar.gz\$" checksums.txt | sha256sum -c -
RUN mkdir /out && tar -xzf "$(cat name).tar.gz" -C /out --strip-components=1

# --- Claude Code (native binary, checksum-verified) ------------------------
# The official install.sh writes into $HOME, which the launcher replaces with a
# bind mount at runtime, and it always fetches `latest`. Mirror its download
# logic instead so the binary lands in the image at a fixed, pinnable version.
FROM fetch AS claude
ARG CLAUDE_VERSION
ARG TARGETARCH
ARG CLAUDE_RELEASES=https://downloads.claude.ai/claude-code-releases
RUN set -eu; \
    case "${CLAUDE_VERSION}" in \
      stable|latest) v="$(curl -fsSL "${CLAUDE_RELEASES}/${CLAUDE_VERSION}")" ;; \
      *) v="${CLAUDE_VERSION}" ;; \
    esac; \
    echo "${v}" > version
RUN case "${TARGETARCH}" in amd64) echo linux-x64 ;; arm64) echo linux-arm64 ;; esac > platform
RUN curl -fsSL "${CLAUDE_RELEASES}/$(cat version)/manifest.json" \
      | jq -er --arg p "$(cat platform)" '.platforms[$p].checksum' > sha256
RUN curl -fsSL -o claude "${CLAUDE_RELEASES}/$(cat version)/$(cat platform)/claude" \
 && echo "$(cat sha256)  claude" | sha256sum -c - \
 && chmod 0755 claude

# --- the image -------------------------------------------------------------
FROM debian:trixie-slim

ENV DEBIAN_FRONTEND=noninteractive

# --- system packages, one apt group per layer ------------------------------
RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl wget gnupg \
      git git-lfs openssh-client \
      jq less nano vim-tiny procps psmisc file \
      unzip zip xz-utils zstd \
      locales tzdata \
      ripgrep fd-find
RUN ln -s "$(command -v fdfind)" /usr/local/bin/fd

RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
      build-essential gdb cmake ninja-build pkg-config clang clangd lldb

# libonig-dev is here for the Ansible block below: on arm64 onigurumacffi,
# which ansible-navigator needs, has no wheel and builds against system
# oniguruma.
RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
      python3 python3-dev python3-venv python3-pip libonig-dev

RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
      ruby-full

# --- Node.js ---------------------------------------------------------------
COPY --from=node /out/ /usr/local/
RUN node --version && npm --version

# --- Go --------------------------------------------------------------------
COPY --from=go /out/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH
RUN go version

# --- uv (Python package manager; also installs the Ansible tooling) --------
# Not in Debian, and what makes --git-ro useful to a Python project: uv reads
# ~/.netrc for index credentials on its own, and for a git+https dependency it
# asks the git credential helper — the netrc-ro one registered further down.
# Neither half needs wiring up.
COPY --from=uv /out/uv /out/uvx /usr/local/bin/
RUN uv --version && uvx --version

# uv hardlinks out of its cache into the venv it is building. The cache is on
# the container filesystem and the venv is usually inside a bind-mounted
# project, so the link fails across devices and uv falls back to copying —
# after saying so on every install. Ask for the copy up front.
ENV UV_LINK_MODE=copy

# --- Ansible (one uv venv, entry points symlinked onto PATH) ---------------
# ansible-lint, molecule and ansible-navigator each read collections out of the
# environment they run in, so they share a venv with the full `ansible` bundle
# rather than getting one each: a lint run has to see what a playbook run sees.
# /opt keeps it clear of ~, which the launcher replaces with bind mounts. The
# venv's entry points carry an absolute shebang, so symlinking them into
# /usr/local/bin is enough and needs no PATH entry. The glob is deliberately not
# bin/*: that directory also holds black, jsonschema and other transitive
# scripts with no business in /usr/local/bin.
#
# The `uv/tools` in the path is load-bearing, unfortunately. Reaching ansible-
# lint by symlink means its own bin dir is not on PATH, so it prepends it and
# prints "PATH altered ... usually a sign of broken local setup" unless every
# path it injects looks like pipx's tool store or uv's. It is a uv tool env, so
# let it look like one; the alternative is that warning on every lint run.
ARG ANSIBLE_VERSION=14.4.0
ARG ANSIBLE_LINT_VERSION=26.9.0
ARG MOLECULE_VERSION=26.9.0
ARG ANSIBLE_NAVIGATOR_VERSION=26.9.0
RUN uv venv --python /usr/bin/python3 /opt/uv/tools/ansible
RUN uv pip install --no-cache --python /opt/uv/tools/ansible/bin/python \
      "ansible==${ANSIBLE_VERSION}" \
      "ansible-lint==${ANSIBLE_LINT_VERSION}" \
      "molecule==${MOLECULE_VERSION}" \
      "ansible-navigator==${ANSIBLE_NAVIGATOR_VERSION}"
RUN ln -s /opt/uv/tools/ansible/bin/ansible* \
          /opt/uv/tools/ansible/bin/molecule \
          /opt/uv/tools/ansible/bin/yamllint \
          /usr/local/bin/
RUN set -eux; \
    ansible --version; \
    ansible-galaxy collection list 2>/dev/null | grep -q community.general; \
    ansible-lint --version; molecule --version; \
    ansible-navigator --version; yamllint --version

# ansible-navigator's default is to run the playbook inside an execution
# environment under podman, which only works when the launcher was given
# --containers. Run local instead; -e ANSIBLE_NAVIGATOR_EXECUTION_ENVIRONMENT=True
# alongside --containers to get the EE back. Its log defaults to
# ./ansible-navigator.log, which is a file dropped in whatever repo you mounted;
# move it out of the way.
ENV ANSIBLE_NAVIGATOR_EXECUTION_ENVIRONMENT=False \
    ANSIBLE_NAVIGATOR_LOG_FILE=/tmp/ansible-navigator.log

# --- GitHub CLI ------------------------------------------------------------
# Not in Debian. Worth having: a mounted ~/.gitconfig commonly wires `gh` in as
# a credential helper by absolute path, so /usr/bin/gh is symlinked too.
COPY --from=gh /out/bin/gh /usr/local/bin/gh
RUN ln -sf /usr/local/bin/gh /usr/bin/gh && gh --version

# --- browser testing: Playwright with Chromium and Firefox -----------------
# Installed globally (the CLI, plus the `playwright` module for scripts: NODE_PATH
# points at it) with the browsers in /opt, clear of ~, which the launcher replaces
# with bind mounts. install-deps pulls the system libraries and fonts the
# browsers need via apt. Each browser's chmod shares its install's layer, since
# a chmod in a later layer would copy the whole browser into that layer again.
# Chromium's own sandbox needs user namespaces that Docker's default seccomp
# profile refuses, so launch it with `--no-sandbox` (the container is the
# sandbox) or run the launcher with --containers.
ARG PLAYWRIGHT_VERSION=1.57.0
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/playwright-browsers \
    NODE_PATH=/usr/local/lib/node_modules
RUN --mount=type=cache,target=/root/.npm \
    npm install -g "playwright@${PLAYWRIGHT_VERSION}" && playwright --version
RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    playwright install-deps chromium firefox
RUN playwright install chromium \
 && chmod -R a+rX /opt/playwright-browsers \
 && rm -rf /tmp/*
RUN playwright install firefox \
 && chmod -R a+rX /opt/playwright-browsers/firefox-* \
 && rm -rf /tmp/*

# --- rootless containers: buildah builds, podman runs ----------------------
# The container user has no root and no docker socket, so images are built and
# run in a user namespace instead: newuidmap (uidmap) maps the subuid range
# granted further down, and inside it buildah and podman are root over the
# image's files and nothing else. Neither can get that far under Docker's
# default seccomp profile, which refuses unshare(2) — the launcher lifts that
# with --containers, and without it both fail on their first namespace.
#
# Not kaniko: it unpacks every base image over its own /, which needs real root
# and would flatten the toolchains in this image on the first build.
#
# Recommends are skipped as everywhere else, which drops passt, slirp4netns and
# fuse-overlayfs on purpose. The two network helpers need /dev/net/tun, which
# the sandbox does not have; containers share its network instead (netns =
# "host" below), so --net none reaches them too. fuse-overlayfs is the fallback
# for kernels without unprivileged overlay mounts (< 5.13); the storage the
# launcher mounts is a real filesystem, so native overlay works there.
RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
      buildah podman uidmap crun catatonit
RUN buildah --version && podman --version

# Defaults for a container that is itself inside a container. Drop-ins, so the
# Debian-shipped base files stay untouched:
#   * no cgroup delegation and no systemd, so no cgroups and no journald;
#   * the sandbox's network namespace, for the /dev/net/tun reason above;
#   * chroot isolation for RUN steps — what buildah's own image ships, and the
#     mode that needs the fewest nested namespaces;
#   * short names resolve on docker.io only, so `FROM python:3.13` means what it
#     means to docker instead of stopping to ask which registry.
RUN mkdir -p /etc/containers/containers.conf.d /etc/containers/registries.conf.d
RUN printf '%s\n' \
      '[containers]' \
      'netns = "host"' \
      'cgroups = "disabled"' \
      'log_driver = "k8s-file"' \
      '' \
      '[engine]' \
      'cgroup_manager = "cgroupfs"' \
      'events_logger = "file"' \
      > /etc/containers/containers.conf.d/50-app-sandbox.conf
RUN printf '%s\n' \
      'unqualified-search-registries = ["docker.io"]' \
      > /etc/containers/registries.conf.d/50-app-sandbox.conf

ENV BUILDAH_ISOLATION=chroot

# --- Claude Code -----------------------------------------------------------
COPY --from=claude /dl/claude /usr/local/bin/claude
COPY --from=claude /dl/version /etc/claude-code-version

# --- read-only git credentials ---------------------------------------------
# `sandbox claude-code --git-ro` mounts a netrc holding a read-only forge token at
# ~/.netrc. Go finds that by itself (GOAUTH defaults to netrc); git needs a
# helper, and Debian's contrib/credential/netrc directory is empty, so ship one.
#
# Registered here at the system level rather than injected per run: with no
# netrc mounted the helper finds nothing and git falls through to the helpers
# named by a mounted ~/.gitconfig, which is the existing default-sandbox
# behaviour. `git config --system` appends, leaving the git-lfs filters alone.
COPY --from=helpers /out/git-credential-netrc-ro /usr/local/bin/git-credential-netrc-ro
RUN git config --system credential.helper netrc-ro \
 && git config --system --get credential.helper
RUN printf 'protocol=https\nhost=example.invalid\n\n' \
      | NETRC=/dev/null git-credential-netrc-ro get

# --- status line -----------------------------------------------------------
# Shows the launch configuration (--git, --git-ro, --containers, ...) under the
# prompt. The launcher enables it per run with `claude --settings`.
COPY --from=helpers /out/app-sandbox-statusline /usr/local/bin/app-sandbox-statusline
RUN echo '{}' | APP_SANDBOX_FLAGS='git-ro containers' app-sandbox-statusline

# --- home ------------------------------------------------------------------
# Whoever runs the image owns nothing in it, so home and the tool directories
# under it are world-writable, like /tmp: only one uid ever runs in a container,
# and what it creates there is its own. Home stays on the container's disk
# rather than a tmpfs, because the Go, npm and uv caches would live in RAM.
# .local/share/containers must exist: docker seeds the --containers volume
# mounted there from this directory's mode.
RUN mkdir -p /projects \
 && install -d -m 1777 /home/sandbox /home/sandbox/.npm-global /home/sandbox/go /home/sandbox/.gem \
      /home/sandbox/.cache /home/sandbox/.config /home/sandbox/.local \
      /home/sandbox/.local/bin /home/sandbox/.local/share \
      /home/sandbox/.local/share/containers /home/sandbox/.local/state

# 65536 subordinate ids for buildah/podman, so an image's own users (_apt,
# nobody, ...) have somewhere to map. Granted by name, since the uid is the
# caller's; the launcher's passwd always calls it `sandbox`. The range must not
# contain the user's own uid/gid or the kernel rejects the map, so it starts at
# 2^31, far above any real id (the launcher refuses one inside it). Podman's
# per-session state goes in XDG_RUNTIME_DIR, a tmpfs the launcher provides.
RUN echo "sandbox:2147483648:65536" > /etc/subuid \
 && echo "sandbox:2147483648:65536" > /etc/subgid

ENV HOME=/home/sandbox \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    DISABLE_AUTOUPDATER=1 \
    NPM_CONFIG_PREFIX=/home/sandbox/.npm-global \
    GOPATH=/home/sandbox/go \
    GEM_HOME=/home/sandbox/.gem \
    PATH=/home/sandbox/.local/bin:/home/sandbox/.npm-global/bin:/home/sandbox/go/bin:/home/sandbox/.gem/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

# Login shells (`--shell`, `bash -lc`) source /etc/profile, which overwrites PATH
# with Debian's default and would drop Go, npm-global and gem from it.
RUN printf '%s\n' \
      'for d in /home/sandbox/.local/bin /home/sandbox/.npm-global/bin /home/sandbox/go/bin /home/sandbox/.gem/bin /usr/local/go/bin; do' \
      '  case ":$PATH:" in *":$d:"*) ;; *) PATH="$d:$PATH" ;; esac' \
      'done' \
      'export PATH' \
      > /etc/profile.d/10-app-sandbox.sh

LABEL sandbox.description="Claude Code sandbox"

# The launcher always passes --user; this only keeps a bare `docker run` off root.
USER 65534:65534
WORKDIR /projects
CMD ["claude"]
