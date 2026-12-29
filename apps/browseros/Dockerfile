# BrowserOS sandbox image: the claude-code image plus BrowserOS neo (a Chromium fork, packaged as
# "browserclaw") and with-browseros, which starts the browser before claude.
#
# BASE is the claude-code image; the launcher builds it first when missing and passes its tag. One
# image serves every user: the launcher runs it as the caller's uid:gid.
#
# Layer order is by weight and by how rarely the layer changes: the apt installs come first, the
# download next, and everything that depends on a build argument after its ARG line.

ARG BASE=app-sandbox-claude-code:latest
FROM ${BASE}

USER root
ENV DEBIAN_FRONTEND=noninteractive

# --- what the browser needs at run time, beyond its package's Depends (heaviest) ---
RUN apt-get update && apt-get install -y --no-install-recommends \
      libgl1-mesa-dri libpulse0 xdg-utils \
 && rm -rf /var/lib/apt/lists/*

# --- fonts from debian (large, separate so changing them leaves the rest cached) ---
RUN apt-get update && apt-get install -y --no-install-recommends \
      fonts-liberation fonts-noto-core fonts-noto-color-emoji \
 && rm -rf /var/lib/apt/lists/*

# --- the browser --------------------------------------------------------------
# The CDN serves only the latest build, under a fixed name, and no checksum is published: the
# sha256 and version are printed so a build can be pinned with BROWSEROS_SHA256, which is checked
# when set. apt resolves the package's Depends. Its own layer: it is the one most likely to fail.
#
# chrome_sandbox is Chromium's setuid fallback. Under no-new-privileges and no capabilities it can
# never work; without it, Chromium uses its user-namespace sandbox (see seccomp.json) or refuses.
ARG TARGETARCH
ARG BROWSEROS_SHA256=
RUN set -eux; \
    case "${TARGETARCH:-amd64}" in \
      amd64) deb=BrowserOS_neo.deb ;; \
      arm64) deb=BrowserOS_neo-arm64.deb ;; \
      *) echo "browseros: no build for ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL --retry 5 --retry-all-errors -o /tmp/browseros.deb "https://cdn.browseros.com/download/${deb}"; \
    echo "browseros: $(dpkg-deb -f /tmp/browseros.deb Package) $(dpkg-deb -f /tmp/browseros.deb Version), sha256 $(sha256sum /tmp/browseros.deb | cut -d' ' -f1)"; \
    if [ -n "${BROWSEROS_SHA256}" ]; then echo "${BROWSEROS_SHA256}  /tmp/browseros.deb" | sha256sum -c -; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends /tmp/browseros.deb; \
    rm -rf /var/lib/apt/lists/* /tmp/browseros.deb; \
    rm -f /usr/lib/browserclaw/chrome_sandbox; \
    test -x /usr/bin/browserclaw

# --- mount points the launcher fills --------------------------------------------
RUN mkdir -p /etc/chromium/policies/managed

# --- the launcher's entry point --------------------------------------------------
COPY with-browseros /usr/local/bin/with-browseros

LABEL sandbox.description="Claude Code with BrowserOS neo"

# The launcher always passes --user; this only keeps a bare `docker run` off root.
USER 65534:65534
WORKDIR /projects
CMD ["with-browseros", "claude"]
