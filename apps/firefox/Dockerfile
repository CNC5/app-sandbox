# Firefox sandbox image: just the browser, curl (the seal's exit-IP check runs it) and tzdata.
#
# Built by `sandbox firefox --build` with the calling user's ids, so a profile directory mounted
# from the host stays owned by that user.
#
# Layer order is by weight and by how rarely the layer changes: the big apt installs come first, the
# flaky download next, and everything that depends on a build argument (the user's ids, the
# MSCOREFONTS switch) last, so changing an argument rebuilds only the layers after its ARG line.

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

# --- the user (depends on the caller's ids, so last) -----------------------
ARG UID=1000
ARG GID=1000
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
    mkdir -p /home/sandbox/profile; \
    chown -R "${UID}:${GID}" /home/sandbox; \
    install -d -m 0700 -o "${UID}" -g "${GID}" "/run/user/${UID}"

ENV HOME=/home/sandbox \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    XDG_RUNTIME_DIR=/run/user/${UID}

# Read by the launcher to detect a uid/gid mismatch between image and caller.
LABEL sandbox.uid="${UID}" \
      sandbox.gid="${GID}" \
      sandbox.description="Firefox sandbox"

USER ${UID}:${GID}
WORKDIR /home/sandbox
CMD ["firefox", "--no-remote", "--profile", "/home/sandbox/profile"]
