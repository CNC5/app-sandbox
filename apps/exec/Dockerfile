# Image for `sandbox exec`: only what the seal and the container user need. The program itself and
# everything it links against come from the host, whose /usr and /opt the launcher mounts over this
# image's read-only.
#
# What the seal runs here, before any host mount: curl (the exit-IP check) and tzdata (the check
# that the exit city's zone exists). What survives the host mounts: /etc (passwd and group, so the
# container user resolves) and /sandbox, holding a static tini to be the container's init. Docker's
# own --init cannot be used: it is mounted at /sbin/docker-init, inside the host's read-only /usr.

FROM debian:trixie-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl tzdata tini \
 && install -D -m 0755 /usr/bin/tini-static /sandbox/bin/tini \
 && /sandbox/bin/tini --version \
 && rm -rf /var/lib/apt/lists/*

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
    mkdir -p /projects; \
    chown -R "${UID}:${GID}" /home/sandbox /projects; \
    install -d -m 0700 -o "${UID}" -g "${GID}" "/run/user/${UID}"

ENV HOME=/home/sandbox \
    XDG_RUNTIME_DIR=/run/user/${UID}

# Read by the launcher to detect a uid/gid mismatch between image and caller.
LABEL sandbox.uid="${UID}" \
      sandbox.gid="${GID}" \
      sandbox.description="Host program sandbox"

USER ${UID}:${GID}
WORKDIR /home/sandbox
ENTRYPOINT []
CMD ["/sandbox/bin/tini", "--", "true"]
