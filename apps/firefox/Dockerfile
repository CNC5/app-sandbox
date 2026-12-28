# Firefox sandbox image: just the browser, curl (the seal's exit-IP check runs it) and tzdata.
#
# One image serves every user: the launcher runs it as the caller's uid:gid, so a profile directory
# mounted from the host stays theirs.
#
# Layer order is by weight and by how rarely the layer changes: the big apt installs come first, the
# flaky download next, and everything that depends on a build argument (the MSCOREFONTS switch)
# last, so changing an argument rebuilds only the layers after its ARG line.

FROM debian:trixie-slim

ENV DEBIAN_FRONTEND=noninteractive

# --- the browser and what it needs at run time (heaviest) ------------------
RUN apt-get update && apt-get install -y --no-install-recommends \
      firefox-esr ca-certificates curl tzdata locales \
      libgl1-mesa-dri libpulse0 \
 && rm -rf /var/lib/apt/lists/*

# --- fonts from debian (large, separate so changing them leaves Firefox cached) ---
RUN apt-get update && apt-get install -y --no-install-recommends \
      fonts-liberation fonts-noto-core fonts-noto-color-emoji \
 && rm -rf /var/lib/apt/lists/*

# --- mount points the launcher fills, and fontconfig for them --------------
RUN mkdir -p /usr/lib/firefox-esr/defaults/pref /usr/share/fonts/windows

# --- Microsoft's core fonts (downloads from SourceForge at build time) ------
# Arial, Times New Roman, Verdana, ... from debian contrib under Microsoft's EULA; MSCOREFONTS=1
# accepts it on your behalf, 0 skips them. Its own layer: it is the one most likely to fail, and a
# retry must not redo the apt installs above.
ARG MSCOREFONTS=1
RUN set -eux; \
    if [ "${MSCOREFONTS}" = 1 ]; then \
      sed -i 's/^Components: main$/Components: main contrib/' /etc/apt/sources.list.d/debian.sources; \
      echo 'ttf-mscorefonts-installer msttcorefonts/accepted-mscorefonts-eula select true' | debconf-set-selections; \
      apt-get update; \
      apt-get install -y --no-install-recommends cabextract wget ttf-mscorefonts-installer; \
      rm -rf /var/lib/apt/lists/*; \
      fc-cache -f; \
      fc-match Arial | grep -qi arial; \
    fi

# --- home ------------------------------------------------------------------
# The image has no user: the launcher runs it as the caller's uid:gid, mounts a passwd naming that
# uid, and puts a tmpfs of the caller's over /home/sandbox. This is only the mount point.
RUN mkdir -p /home/sandbox/profile

ENV HOME=/home/sandbox \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8

LABEL sandbox.description="Firefox sandbox"

# The launcher always passes --user; this only keeps a bare `docker run` off root.
USER 65534:65534
WORKDIR /home/sandbox
CMD ["firefox", "--no-remote", "--profile", "/home/sandbox/profile"]
