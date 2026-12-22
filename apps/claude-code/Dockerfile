# Claude Code sandbox image.
#
# Build with the calling user's ids so files written into bind-mounted projects
# stay owned by that user on the host:
#   docker build --build-arg UID=$(id -u) --build-arg GID=$(id -g) -t app-sandbox-claude-code:latest .
# The `sandbox` launcher does this for you.

ARG GO_VERSION=1.27.1

# --- helpers ---------------------------------------------------------------
# The credential helper and the status line are Go programs (helpers/), built
# here so that neither the source nor a second toolchain ends up in the image.
FROM golang:${GO_VERSION}-trixie AS helpers
WORKDIR /src
COPY helpers/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./...

FROM debian:trixie-slim

ARG UID=1000
ARG GID=1000
ARG CLAUDE_VERSION=stable
ARG NODE_VERSION=24.21.0
ARG GO_VERSION

ENV DEBIAN_FRONTEND=noninteractive

# --- system packages -------------------------------------------------------
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl wget gnupg \
      git git-lfs openssh-client \
      jq less nano vim-tiny procps psmisc file \
      unzip zip xz-utils zstd \
      locales tzdata \
      ripgrep fd-find \
      build-essential gdb cmake ninja-build pkg-config clang clangd lldb \
      libonig-dev \
      python3 python3-dev python3-venv python3-pip \
      ruby-full \
 && ln -s "$(command -v fdfind)" /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/*

# --- Node.js (official tarball, current LTS) -------------------------------
RUN set -eux; \
    case "$(dpkg --print-architecture)" in \
      amd64) node_arch=x64 ;; \
      arm64) node_arch=arm64 ;; \
      *) echo "unsupported architecture: $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    tarball="node-v${NODE_VERSION}-linux-${node_arch}.tar.xz"; \
    curl -fsSL -o "/tmp/${tarball}" "https://nodejs.org/dist/v${NODE_VERSION}/${tarball}"; \
    curl -fsSL "https://nodejs.org/dist/v${NODE_VERSION}/SHASUMS256.txt" \
      | grep " ${tarball}\$" | sed "s|  |  /tmp/|" | sha256sum -c -; \
    tar -xJf "/tmp/${tarball}" -C /usr/local --strip-components=1 \
      --exclude CHANGELOG.md --exclude LICENSE --exclude README.md; \
    rm -f "/tmp/${tarball}"; \
    node --version; npm --version

# --- Go (official tarball) -------------------------------------------------
RUN set -eux; \
    case "$(dpkg --print-architecture)" in \
      amd64) go_arch=amd64 ;; \
      arm64) go_arch=arm64 ;; \
      *) echo "unsupported architecture: $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    tarball="go${GO_VERSION}.linux-${go_arch}.tar.gz"; \
    curl -fsSL -o "/tmp/${tarball}" "https://go.dev/dl/${tarball}"; \
    curl -fsSL "https://go.dev/dl/?mode=json&include=all" \
      | jq -er --arg f "${tarball}" '[.[].files[] | select(.filename == $f)][0].sha256' > /tmp/go.sha256; \
    echo "$(cat /tmp/go.sha256)  /tmp/${tarball}" | sha256sum -c -; \
    tar -xzf "/tmp/${tarball}" -C /usr/local; \
    rm -f "/tmp/${tarball}" /tmp/go.sha256; \
    /usr/local/go/bin/go version

ENV PATH=/usr/local/go/bin:$PATH

# --- uv (Python package manager; also installs the Ansible tooling) --------
# Not in Debian, and what makes --git-ro useful to a Python project: uv reads
# ~/.netrc for index credentials on its own, and for a git+https dependency it
# asks the git credential helper — the netrc-ro one registered further down.
# Neither half needs wiring up.
ARG UV_VERSION=0.12.20
RUN set -eux; \
    case "$(dpkg --print-architecture)" in \
      amd64) uv_arch=x86_64-unknown-linux-gnu ;; \
      arm64) uv_arch=aarch64-unknown-linux-gnu ;; \
      *) echo "unsupported architecture: $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    tarball="uv-${uv_arch}.tar.gz"; \
    base="https://github.com/astral-sh/uv/releases/download/${UV_VERSION}"; \
    curl -fsSL -o "/tmp/${tarball}" "${base}/${tarball}"; \
    curl -fsSL "${base}/${tarball}.sha256" \
      | grep " ${tarball}\$" | sed "s|  |  /tmp/|" | sha256sum -c -; \
    tar -xzf "/tmp/${tarball}" -C /tmp; \
    install -m 0755 "/tmp/uv-${uv_arch}/uv" /usr/local/bin/uv; \
    install -m 0755 "/tmp/uv-${uv_arch}/uvx" /usr/local/bin/uvx; \
    rm -rf "/tmp/${tarball}" "/tmp/uv-${uv_arch}"; \
    uv --version; uvx --version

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
# libonig-dev is in the apt list above for this block: on arm64 onigurumacffi,
# which ansible-navigator needs, has no wheel and builds against system
# oniguruma.
ARG ANSIBLE_VERSION=14.4.0
ARG ANSIBLE_LINT_VERSION=26.9.0
ARG MOLECULE_VERSION=26.9.0
ARG ANSIBLE_NAVIGATOR_VERSION=26.9.0
RUN set -eux; \
    uv venv --python /usr/bin/python3 /opt/uv/tools/ansible; \
    uv pip install --no-cache --python /opt/uv/tools/ansible/bin/python \
      "ansible==${ANSIBLE_VERSION}" \
      "ansible-lint==${ANSIBLE_LINT_VERSION}" \
      "molecule==${MOLECULE_VERSION}" \
      "ansible-navigator==${ANSIBLE_NAVIGATOR_VERSION}"; \
    for bin in /opt/uv/tools/ansible/bin/ansible* \
               /opt/uv/tools/ansible/bin/molecule \
               /opt/uv/tools/ansible/bin/yamllint; do \
      ln -s "${bin}" "/usr/local/bin/$(basename "${bin}")"; \
    done; \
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
ARG GH_VERSION=2.101.0
RUN set -eux; \
    case "$(dpkg --print-architecture)" in \
      amd64) gh_arch=amd64 ;; \
      arm64) gh_arch=arm64 ;; \
      *) echo "unsupported architecture: $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    tarball="gh_${GH_VERSION}_linux_${gh_arch}.tar.gz"; \
    base="https://github.com/cli/cli/releases/download/v${GH_VERSION}"; \
    curl -fsSL -o "/tmp/${tarball}" "${base}/${tarball}"; \
    curl -fsSL "${base}/gh_${GH_VERSION}_checksums.txt" \
      | grep " ${tarball}\$" | sed "s|  |  /tmp/|" | sha256sum -c -; \
    tar -xzf "/tmp/${tarball}" -C /tmp; \
    install -m 0755 "/tmp/gh_${GH_VERSION}_linux_${gh_arch}/bin/gh" /usr/local/bin/gh; \
    ln -sf /usr/local/bin/gh /usr/bin/gh; \
    rm -rf "/tmp/${tarball}" "/tmp/gh_${GH_VERSION}_linux_${gh_arch}"; \
    gh --version

# --- browser testing: Playwright with Chromium and Firefox -----------------
# Installed globally (the CLI, plus the `playwright` module for scripts: NODE_PATH
# points at it) with the browsers in /opt, clear of ~, which the launcher replaces
# with bind mounts. --with-deps pulls the system libraries and fonts the browsers
# need via apt, hence the list cleanup. Chromium's own sandbox needs user
# namespaces that Docker's default seccomp profile refuses, so launch it with
# `--no-sandbox` (the container is the sandbox) or run the launcher with --containers.
ARG PLAYWRIGHT_VERSION=1.57.0
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/playwright-browsers \
    NODE_PATH=/usr/local/lib/node_modules
RUN set -eux; \
    npm install -g "playwright@${PLAYWRIGHT_VERSION}"; \
    playwright install --with-deps chromium firefox; \
    chmod -R a+rX /opt/playwright-browsers; \
    rm -rf /var/lib/apt/lists/* /root/.npm /tmp/*; \
    playwright --version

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
RUN apt-get update && apt-get install -y --no-install-recommends \
      buildah podman uidmap crun catatonit \
 && rm -rf /var/lib/apt/lists/* \
 && buildah --version && podman --version

# Defaults for a container that is itself inside a container. Drop-ins, so the
# Debian-shipped base files stay untouched:
#   * no cgroup delegation and no systemd, so no cgroups and no journald;
#   * the sandbox's network namespace, for the /dev/net/tun reason above;
#   * chroot isolation for RUN steps — what buildah's own image ships, and the
#     mode that needs the fewest nested namespaces;
#   * short names resolve on docker.io only, so `FROM python:3.13` means what it
#     means to docker instead of stopping to ask which registry.
RUN set -eux; \
    mkdir -p /etc/containers/containers.conf.d /etc/containers/registries.conf.d; \
    printf '%s\n' \
      '[containers]' \
      'netns = "host"' \
      'cgroups = "disabled"' \
      'log_driver = "k8s-file"' \
      '' \
      '[engine]' \
      'cgroup_manager = "cgroupfs"' \
      'events_logger = "file"' \
      > /etc/containers/containers.conf.d/50-app-sandbox.conf; \
    printf '%s\n' \
      'unqualified-search-registries = ["docker.io"]' \
      > /etc/containers/registries.conf.d/50-app-sandbox.conf

ENV BUILDAH_ISOLATION=chroot

# --- Claude Code (native binary, checksum-verified) ------------------------
# The official install.sh writes into $HOME, which the launcher replaces with a
# bind mount at runtime, and it always fetches `latest`. Mirror its download
# logic instead so the binary lands in the image at a fixed, pinnable version.
RUN set -eux; \
    base=https://downloads.claude.ai/claude-code-releases; \
    case "${CLAUDE_VERSION}" in \
      stable|latest) version="$(curl -fsSL "${base}/${CLAUDE_VERSION}")" ;; \
      *) version="${CLAUDE_VERSION}" ;; \
    esac; \
    case "$(dpkg --print-architecture)" in \
      amd64) platform=linux-x64 ;; \
      arm64) platform=linux-arm64 ;; \
      *) echo "unsupported architecture: $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    checksum="$(curl -fsSL "${base}/${version}/manifest.json" \
      | jq -er --arg p "${platform}" '.platforms[$p].checksum')"; \
    curl -fsSL -o /usr/local/bin/claude "${base}/${version}/${platform}/claude"; \
    echo "${checksum}  /usr/local/bin/claude" | sha256sum -c -; \
    chmod 0755 /usr/local/bin/claude; \
    echo "${version}" > /etc/claude-code-version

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
RUN set -eux; \
    git config --system credential.helper netrc-ro; \
    git config --system --get credential.helper; \
    printf 'protocol=https\nhost=example.invalid\n\n' \
      | NETRC=/dev/null git-credential-netrc-ro get

# --- status line -----------------------------------------------------------
# Shows the launch configuration (--git, --git-ro, --containers, ...) under the
# prompt. The launcher enables it per run with `claude --settings`.
COPY --from=helpers /out/app-sandbox-statusline /usr/local/bin/app-sandbox-statusline
RUN set -eux; \
    echo '{}' | APP_SANDBOX_FLAGS='git-ro containers' app-sandbox-statusline

# --- user ------------------------------------------------------------------
RUN set -eux; \
    if ! getent group "${GID}" >/dev/null; then groupadd -g "${GID}" sandbox; fi; \
    if ! getent passwd "${UID}" >/dev/null; then \
      useradd -m -u "${UID}" -g "${GID}" -s /bin/bash sandbox; \
    fi; \
    home="$(getent passwd "${UID}" | cut -d: -f6)"; \
    if [ "${home}" != /home/sandbox ]; then \
      mkdir -p /home/sandbox && chown "${UID}:${GID}" /home/sandbox; \
      usermod -d /home/sandbox "$(getent passwd "${UID}" | cut -d: -f1)"; \
    fi; \
    mkdir -p /projects /home/sandbox/.npm-global /home/sandbox/go /home/sandbox/.gem \
             /home/sandbox/.cache /home/sandbox/.config /home/sandbox/.local/bin \
             /home/sandbox/.local/share/containers /home/sandbox/.ssh; \
    chown -R "${UID}:${GID}" /projects /home/sandbox; \
    chmod 0700 /home/sandbox/.ssh

# 65536 subordinate ids for buildah/podman, so an image's own users (_apt,
# nobody, ...) have somewhere to map. The range must not contain the user's own
# uid/gid or the kernel rejects the map, so start above both when they are past
# the usual 100000. XDG_RUNTIME_DIR is where podman keeps per-session state;
# with no login session nothing else creates it.
RUN set -eux; \
    sub=100000; \
    for id in "${UID}" "${GID}"; do [ "${id}" -lt "${sub}" ] || sub=$((id + 1)); done; \
    echo "$(getent passwd "${UID}" | cut -d: -f1):${sub}:65536" > /etc/subuid; \
    echo "$(getent passwd "${UID}" | cut -d: -f1):${sub}:65536" > /etc/subgid; \
    install -d -m 0700 -o "${UID}" -g "${GID}" "/run/user/${UID}"

ENV HOME=/home/sandbox \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    DISABLE_AUTOUPDATER=1 \
    NPM_CONFIG_PREFIX=/home/sandbox/.npm-global \
    GOPATH=/home/sandbox/go \
    GEM_HOME=/home/sandbox/.gem \
    XDG_RUNTIME_DIR=/run/user/${UID} \
    PATH=/home/sandbox/.local/bin:/home/sandbox/.npm-global/bin:/home/sandbox/go/bin:/home/sandbox/.gem/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

# Login shells (`--shell`, `bash -lc`) source /etc/profile, which overwrites PATH
# with Debian's default and would drop Go, npm-global and gem from it.
RUN printf '%s\n' \
      'for d in /home/sandbox/.local/bin /home/sandbox/.npm-global/bin /home/sandbox/go/bin /home/sandbox/.gem/bin /usr/local/go/bin; do' \
      '  case ":$PATH:" in *":$d:"*) ;; *) PATH="$d:$PATH" ;; esac' \
      'done' \
      'export PATH' \
      > /etc/profile.d/10-app-sandbox.sh

# Read by the launcher to detect a uid/gid mismatch between image and caller.
LABEL sandbox.uid="${UID}" \
      sandbox.gid="${GID}" \
      sandbox.description="Claude Code sandbox"

USER ${UID}:${GID}
WORKDIR /projects
CMD ["claude"]
