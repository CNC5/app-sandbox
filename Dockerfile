# Claude Code sandbox image.
#
# Build with the calling user's ids so files written into bind-mounted projects
# stay owned by that user on the host:
#   docker build --build-arg UID=$(id -u) --build-arg GID=$(id -g) -t claude-sandbox:latest .
# The `claude-sandbox` launcher does this for you.

FROM debian:trixie-slim

ARG UID=1000
ARG GID=1000
ARG CLAUDE_VERSION=stable
ARG NODE_VERSION=24.21.0
ARG GO_VERSION=1.27.1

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
      python3 python3-dev python3-venv python3-pip pipx \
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
# `claude-sandbox --git-ro` mounts a netrc holding a read-only forge token at
# ~/.netrc. Go finds that by itself (GOAUTH defaults to netrc); git needs a
# helper, and Debian's contrib/credential/netrc directory is empty, so ship one.
#
# Registered here at the system level rather than injected per run: with no
# netrc mounted the helper finds nothing and git falls through to the helpers
# named by a mounted ~/.gitconfig, which is the existing default-sandbox
# behaviour. `git config --system` appends, leaving the git-lfs filters alone.
COPY git-credential-netrc-ro /usr/local/bin/git-credential-netrc-ro
RUN set -eux; \
    chmod 0755 /usr/local/bin/git-credential-netrc-ro; \
    git config --system credential.helper netrc-ro; \
    git config --system --get credential.helper; \
    printf 'protocol=https\nhost=example.invalid\n\n' \
      | NETRC=/dev/null git-credential-netrc-ro get

# --- user ------------------------------------------------------------------
RUN set -eux; \
    if ! getent group "${GID}" >/dev/null; then groupadd -g "${GID}" claude; fi; \
    if ! getent passwd "${UID}" >/dev/null; then \
      useradd -m -u "${UID}" -g "${GID}" -s /bin/bash claude; \
    fi; \
    home="$(getent passwd "${UID}" | cut -d: -f6)"; \
    if [ "${home}" != /home/claude ]; then \
      mkdir -p /home/claude && chown "${UID}:${GID}" /home/claude; \
      usermod -d /home/claude "$(getent passwd "${UID}" | cut -d: -f1)"; \
    fi; \
    mkdir -p /projects /home/claude/.npm-global /home/claude/go /home/claude/.gem \
             /home/claude/.cache /home/claude/.config /home/claude/.local/bin \
             /home/claude/.ssh; \
    chown -R "${UID}:${GID}" /projects /home/claude; \
    chmod 0700 /home/claude/.ssh

ENV HOME=/home/claude \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    DISABLE_AUTOUPDATER=1 \
    NPM_CONFIG_PREFIX=/home/claude/.npm-global \
    GOPATH=/home/claude/go \
    GEM_HOME=/home/claude/.gem \
    PATH=/home/claude/.local/bin:/home/claude/.npm-global/bin:/home/claude/go/bin:/home/claude/.gem/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin

# Login shells (`--shell`, `bash -lc`) source /etc/profile, which overwrites PATH
# with Debian's default and would drop Go, npm-global and gem from it.
RUN printf '%s\n' \
      'for d in /home/claude/.local/bin /home/claude/.npm-global/bin /home/claude/go/bin /home/claude/.gem/bin /usr/local/go/bin; do' \
      '  case ":$PATH:" in *":$d:"*) ;; *) PATH="$d:$PATH" ;; esac' \
      'done' \
      'export PATH' \
      > /etc/profile.d/10-claude-sandbox.sh

# Read by the launcher to detect a uid/gid mismatch between image and caller.
LABEL sandbox.uid="${UID}" \
      sandbox.gid="${GID}" \
      sandbox.description="Claude Code sandbox"

USER ${UID}:${GID}
WORKDIR /projects
CMD ["claude"]
