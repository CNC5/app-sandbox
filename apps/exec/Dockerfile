# Image for `sandbox exec`: only what the seal and the container user need. The program itself and
# everything it links against come from the host, whose /usr and /opt the launcher mounts over this
# image's read-only.
#
# What the seal runs here, before any host mount: curl (the exit-IP check) and tzdata (the check
# that the exit city's zone exists). What survives the host mounts: the image's /etc (the launcher
# generates passwd and group from it, so the container user resolves) and /sandbox, holding a static
# tini to be the container's init. Docker's own --init cannot be used: it is mounted at
# /sbin/docker-init, inside the host's read-only /usr.

FROM debian:trixie-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl tzdata tini \
 && install -D -m 0755 /usr/bin/tini-static /sandbox/bin/tini \
 && /sandbox/bin/tini --version \
 && rm -rf /var/lib/apt/lists/*

# --- home ------------------------------------------------------------------
# The image has no user: the launcher runs it as the caller's uid:gid, mounts a passwd naming that
# uid, and puts a tmpfs of the caller's over /home/sandbox. These are only mount points.
RUN mkdir -p /home/sandbox /projects

ENV HOME=/home/sandbox

LABEL sandbox.description="Host program sandbox"

# The launcher always passes --user; this only keeps a bare `docker run` off root.
USER 65534:65534
WORKDIR /home/sandbox
ENTRYPOINT []
CMD ["/sandbox/bin/tini", "--", "true"]
