# app-sandbox

Run an app in a throwaway, sealed Docker container, without it feeling like one. There are four
apps — **`claude-code`** (Claude Code with a full dev toolchain), **`firefox`**, **`browseros`**
(BrowserOS neo, a Chromium fork for AI agents) and **`exec`** (any host program) — and they share
one seal: a host bridge, an exit-IP allowlist checked before start,
a profile bound to its exit city, your uid:gid, and no capabilities.

Containers are `--rm`. What persists is explicit: the project you mount, the app's
[profile](#profiles), and any [repo instances](#repo-instances).

## Install

Needs Go 1.27+ and Docker.

```sh
git clone https://github.com/CNC5/app-sandbox
make -C app-sandbox                          # builds ./app-sandbox
install app-sandbox/app-sandbox ~/.local/bin/
```

`make` builds a static binary with `apps/` (each app's Dockerfile and files) embedded, so it can be
copied anywhere; at run time it unpacks them to `~/.cache/app-sandbox/apps/<version>/`. Use `make`
rather than `go build`, which lacks the embedded `internal/assets/apps.tar`, and rerun it after
pulling. `make test` runs the tests.

Each app's image is built on first run (claude-code downloads ~600MB of toolchains), or explicitly
with `app-sandbox <app> --build --no-run`. `--build` is also how you update an app.

## Quick start

```sh
cd ~/some/project
app-sandbox claude-code                     # Claude Code, project at /projects/project
app-sandbox claude-code --resume            # pick up a session from an earlier container
app-sandbox claude-code -p 'explain this repo'  # unknown arguments go to claude verbatim
app-sandbox claude-code --shell             # bash instead, same mounts
app-sandbox claude-code git@github.com:me/app.git  # clone into a persistent instance and work there

app-sandbox firefox --profile work --audio --gpu
app-sandbox firefox -- --private-window     # everything after -- goes to firefox
app-sandbox --profile work browseros --gpu  # Claude Code driving BrowserOS; shared flags go anywhere

app-sandbox exec -- python3 script.py       # a host program, $PWD at /projects/<name>
app-sandbox exec -m ~/Videos --wayland --gpu --audio mpv /projects/Videos/x.mkv
```

**`app-sandbox <app> --help` lists every option and environment variable.** The shared flags
(`--profile`, `--net`, `--bridge`, `--no-bridge`, `--no-ip-check`, `--rebind`, `-e`, `--image`,
`--build`, `--no-run`, `--docker-arg`, `--list-profiles`) are top-level, `app-sandbox [flags] <app>
[app flags] [args...]`, and are accepted after the app's name too. This README covers what they add
up to.

## The seal

Every app attaches to a host bridge (default `br-sandbox`) through a docker network the launcher
creates on it: non-masquerading, adopting the bridge's own subnet, with `gateway_mode_ipv4=routed`.
The bridge itself is expected to route to an egress interface — a VPN, say.

Before starting, the launcher asks `ip-api.com` from a throwaway container on that network for the
exit IP, and refuses to run unless it is on the allowlist *and* geolocates to the city listed for it.
On success `TZ` is set to that city's timezone. The allowlist is `ip=city` entries (IPs or IPv4
CIDRs), from `$APP_SANDBOX_ALLOWED_IPS`, else the profile's `allow` lines, else
`~/.config/app-sandbox/allowed-ips` (one per line). It fails closed: no entries, no run.

Containers run as your uid:gid (files stay yours), with no capabilities, `no-new-privileges` and a
`--pids-limit` of 4096. Images have no user of their own, so one image serves every user on a
machine: the launcher mounts a read-only `/etc/passwd` and `/etc/group` naming your uid `sandbox`,
regenerated on every run from the image's own and kept in `$XDG_RUNTIME_DIR`, out of any sandbox's
reach. Every app lets you opt out of parts of the seal (`--no-bridge`, `--no-ip-check`, `--net none`).

## Profiles

Each app keeps its persistent state in a named profile (`--profile NAME`, default `default`):

| App | Kept in the profile |
|---|---|
| `claude-code` | `~/.claude/`, `~/.claude.json` — login, settings, plugins, session and prompt history |
| `firefox` | `~/profile/` — the Firefox profile |
| `browseros` | `claude-code`'s, plus `~/.browseros/` — the browser's user-data-dir |
| `exec` | `~/.config/`, `~/.local/share/`, `~/.local/state/` |

A profile *name* is one network identity shared by every app: its bridge, allowed exits and bound
city apply to all of them, while each app keeps its own data.

```
~/.local/share/app-sandbox/profiles/<app>/<name>/   # the data, mode 700
~/.local/share/app-sandbox/bindings/<name>.city     # the exit city it is bound to
~/.config/app-sandbox/profiles/<name>.conf          # its bridge and allowed exits (optional)
```

- **A profile is bound to the exit city of its first run** and refused from any other until
  `--rebind`. The record lives outside the profile, so the sandbox cannot rewrite it. A bound
  profile is also refused when no city was checked, except under `--net none`.
- Started on a terminal without `--profile`, an app asks which profile to use, and offers to create
  one: pick a bridge, and type the allowed exits or have them discovered from that bridge.
- `app-sandbox --list-profiles` shows every name with its bridge, city and apps.

A profile's `.conf` makes `--profile` the only argument a run needs:

```
# ~/.config/app-sandbox/profiles/work.conf
bridge = br-nyc
bridge-subnet = 10.20.0.0/24        # optional, when the bridge has several
bridge-ip-range = 10.20.0.128/25    # optional, to stay clear of a DHCP pool
bridge-gateway-mode = routed        # empty = docker's default
allow = 203.0.113.0/24=New York     # repeatable; replaces the global allowlist
allow = 198.51.100.7=Newark
```

Flags win over the environment (`APP_SANDBOX_*`), which wins over this file. The file is never
mounted, and it fails closed: an unknown key, a malformed or repeated entry, or group/other write
permission stops the run.

## Claude Code

The current directory is mounted at `/projects/<name>`; `-m DIR[:NAME]` adds more, each passed to
Claude as `--add-dir`. The host's `~/.claude` is **never** mounted: it names hooks, MCP servers and a
status line that host `claude` runs, so writing it would mean running commands on the host. The
profile holds the sandbox's own config instead.

**`--resume` works across containers** because Claude keys sessions by working directory, and the
project is always at the same path. That makes the mount name the session key: two host directories
with the same basename share history unless you pass `-w othername`.

### Git: no remote writes by default

No credential is forwarded: no ssh agent, no `~/.git-credentials`, no `gh` config. Pushing isn't
blocked, it is impossible. That is a stronger boundary than a `pre-push` hook, a `pushurl` or a
settings deny rule, all of which a shell in the container can undo. So Claude commits, you review the
diff on the host, and you push. Because `.git/config` and `.git/hooks` name commands host git runs,
they are mounted read-only (so `git remote add` and `git push -u` fail in the sandbox — do those on
the host).

When the sandbox does need a remote:

| Flag | Gives it |
|---|---|
| `--git` | The ssh agent (plus the netrc below, if present). Fetch *and* push: an agent can't tell them apart. |
| `--git-ro[=FILE]` | A netrc with a token *you scoped to reads on the forge*. Fetch, `go mod download` and `uv sync` work; push gets a 403. |
| `--ssh-hosts H,...` | A generated ssh config for just those hosts (and their ProxyJump hosts), and an agent holding just their keys. |

For `--git-ro`, put the token in `~/.config/app-sandbox/netrc`, mode 600:

```
machine github.com login x-access-token password github_pat_...
```

On GitHub that is a fine-grained PAT with **Contents: Read-only** (a classic PAT can't be
read-only); on GitLab, `read_repository`; on Gitea or Forgejo, `read:repository`. The launcher only
chooses which credential goes in — the forge decides what it can do. Notes:

- git, Go and uv all read it. `GOPRIVATE`, `GONOPROXY` and `GONOSUMDB` are resolved with host
  `go env` and forwarded, and the launcher warns when a Go project has none set.
- For a forge on a non-default port, write the port in the machine name (`machine forge.corp:3000`);
  Go matches `host:port` verbatim.
- Host-global uv indexes (`~/.config/uv/uv.toml`, `$UV_INDEX`) don't cross; declare them in
  `pyproject.toml` or pass them with `-e`.

None of this stops exfiltration — a container with a network has `curl`. Use `--net none` for that.

### Repo instances

```sh
app-sandbox claude-code git@github.com:me/app.git      # clone -> /projects/app
app-sandbox claude-code git@github.com:me/app.git fix-42  # a second instance of the same repo
app-sandbox claude-code fix-42 --resume                # re-enter: same tree, same conversation
app-sandbox claude-code --pull fix-42                  # fast-forward first (refuses anything else)
app-sandbox claude-code --list-instances
app-sandbox claude-code --rm-instance fix-42           # refuses unpushed work without --force
```

Instances live in `~/.local/share/app-sandbox/instances/<id>` and outlive every container. Cloning
and `--pull` run on the host with host git, so your ssh config and credential helpers apply, and the
sandbox never needed a credential. `$PWD` is not mounted in this mode (`-m .` adds it back). A bare
word is only taken as an instance id if that instance exists, and only before the first argument
forwarded to Claude, so prompts are never eaten.

### In the image

Debian trixie with Claude Code (checksum-verified; pin with `--build-arg CLAUDE_VERSION=...`),
Node.js 24, Python 3.13, uv 0.12, Go 1.27, Ruby 3.3, gcc/clang/cmake/gdb/lldb, Ansible 14 with
ansible-lint, molecule and ansible-navigator, Playwright 1.57 with Chromium and Firefox, git,
git-lfs, gh, ripgrep, fd and jq. Auto-update is off: the image is the update unit.

`--containers` allows rootless buildah and podman inside the sandbox. It lifts docker's seccomp,
AppArmor and `/proc` masking for that container and keeps setuid working, so it is a real loosening
of the seal.

### From the host

- `~/.gitconfig` and `~/.ssh/known_hosts` are mounted read-only; `~/.ssh/config` is not.
- Your git identity is resolved on the host and forwarded, since `includeIf "gitdir:..."` can't match
  under `/projects`. For instances, key it off the remote instead:
  `[includeIf "hasconfig:remote.*.url:git@github.com:acme/**"]`.
- `TERM` and `COLORTERM` pass through; `-e VAR[=VALUE]` passes anything else.

## Firefox

- **Display:** the host's Wayland socket. A Wayland client can do whatever your compositor allows
  any client, so this is weaker than a nested display.
- **Content sandbox:** Firefox's own sandbox needs user namespaces, so the container runs under
  `apps/firefox/seccomp.json` — docker's default plus `unshare`, `clone` and `chroot` — with AppArmor
  on and no capabilities. `--no-content-sandbox` and `--seccomp-unconfined` trade this either way.
- **Fingerprinting:** settings only, no injected JavaScript. Every resist-fingerprinting spoof except
  the UTC clock, so the clock matches the exit city, plus letterboxing, `en-US` and WebRTC
  restricted. Microsoft's core fonts are installed (their EULA, accepted at build;
  `APP_SANDBOX_MSCOREFONTS=0` skips them); `--fonts-dir` adds fonts from a Windows install you own.
  Not covered: TCP/TLS fingerprints and the real GPU behind WebGL.
- `$HOME` is a tmpfs, only the profile survives, and one container runs per profile.

## BrowserOS

`app-sandbox browseros` is `claude-code` with [BrowserOS neo](https://github.com/browseros-ai/BrowserOS)
(AGPL-3.0, a Chromium fork for AI agents) in the same container, and Claude connected to it. It
takes every `claude-code` flag, and Claude starts exactly as it does there.

- **How they connect:** `with-browseros` starts the browser in the background on the host's
  Wayland display. It waits for the browser's MCP proxy on `127.0.0.1:9200`, then runs Claude in
  the foreground with `--mcp-config` pointing at it. The profile's `.claude.json` is not written.
  When Claude exits, the container ends and the browser goes with it.
- **Browser output:** hidden. `--browser-log` writes it to `.browseros.log` in the project, and
  `--browser-log=FILE` writes it to a host file. Either way you can `tail -f` it.
- **Image:** built FROM the `claude-code` image, which is built first if missing. `--build`
  rebuilds only the browser layer; update Claude and the toolchains with
  `app-sandbox claude-code --build`.
- **Profile:** `.claude/` and `.claude.json` as in `claude-code`, plus `.browseros/`, the
  browser's user-data-dir. One container per profile, since Chromium locks that directory.
- **Sandbox:** Chromium's user-namespace sandbox runs under `apps/browseros/seccomp.json`, the
  same profile as Firefox's (regenerate it with `apps/browseros/update-seccomp.sh`). The setuid
  `chrome_sandbox` helper is removed from the image, since it cannot work there. `--containers`
  runs the container unconfined anyway. `--no-browser-sandbox` and `--seccomp-unconfined` trade
  the sandbox either way.
- **Telemetry:** off by default.
  - Chromium's is switched off by managed policies from `apps/browseros/policies.json`, mounted
    read-only: metrics, URL-keyed collection, sign-in, sync, and WebRTC's local addresses.
  - The bundled server's PostHog analytics and Sentry reports are switched off through its
    environment (`CLAW_ANALYTICS_ENABLED=false`, an empty `CLAW_SENTRY_DSN`).
  - `--telemetry` leaves all of it as shipped.
- **Updates:** the CDN serves only the latest build, unversioned and without a checksum. Every
  `--build` prints the package version and its sha256. Set `APP_SANDBOX_BROWSEROS_SHA256` to pin
  it, and a different download then fails the build.
- **MCP proxy reach:** the proxy listens on `0.0.0.0` inside the container. No port is published,
  but other hosts on the sandbox's bridge network could reach it, subject to the browser's own
  setting for remote MCP clients.

## exec

Runs a program from your `$PATH` **against the host's own `/usr` and `/opt`**, mounted read-only
over a minimal image, plus a short list of `/etc` entries (certificates, fonts, `ld.so.cache` and
the like; never `shadow` or ssh config). This needs a merged-usr host.

- Your home is not mounted: `~` is a tmpfs, with the profile's `~/.config`, `~/.local/share` and
  `~/.local/state`. A program outside `/usr` and `/opt` is mounted alone, read-only; whatever it
  needs from around it takes `--ro PATH`.
- `$PWD` is the working directory unless you pass `--no-pwd`; `-m`, `-w`, `--wayland`, `--gpu` and
  `--audio` work as in the other apps.
- No capabilities, so the host's setuid binaries gain nothing. Docker's default seccomp applies,
  so programs that need user namespaces (`bwrap`, a browser's sandbox) don't get them.

## Caveats

- Only mounts and profiles persist. Anything installed with `apt`, `npm -g`, `pip` or `go install`
  vanishes on exit; add it to the app's Dockerfile instead.
- The pids limit of 4096 can be changed with `--docker-arg --pids-limit=N`.

## Adding an app

Implement `launcher.App` in `internal/apps/<name>/` (the contract is documented in
`internal/launcher/launcher.go`), register it in `internal/apps/apps.go`, and put its Dockerfile and
files in `apps/<name>/`; the image needs no user, since the container user, its passwd entry and
its runtime dir come from the launcher. The seal, profiles, project mounts and desktop wiring (`--wayland`, `--gpu`,
`--audio`) are shared, in `internal/seal`, `internal/profile` and `internal/launcher`.

## License

MIT — see [LICENSE](LICENSE).
