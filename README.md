# app-sandbox

Run an app inside a throwaway, sealed Docker container, without it feeling like one. The apps are
[`claude-code`](#usage) (Claude Code, the one most of this README is about) and
[`firefox`](#firefox), and [`exec`](#any-host-program-sandbox-exec), which runs any host program;
every app shares the same seal: a host bridge, an exit-IP
allowlist checked before start, a profile bound to its exit city, your uid:gid and no capabilities.

For `claude-code`:

- The current directory is mounted at `/projects/<name>` and becomes the working directory.
- The container runs as **your** uid:gid, so files Claude writes stay owned by you — no root-squashed
  permissions to clean up afterwards.
- Containers are `--rm` and store nothing. All state lives in a [profile](#profiles): a Claude Code
  config of the sandbox's own, `~/.local/share/app-sandbox/profiles/claude-code/default/`, which
  is bind-mounted in — so `sandbox claude-code --resume` works across containers, and you log in
  once rather than every run.
  The host's `~/.claude` is never mounted (see [Caveats](#caveats)).
- **No git credential is forwarded**, so the sandbox cannot push. Review the diff on the host and
  push from there, or pass `--git` to hand it the ssh agent.
- Extra directories can be mounted alongside the project with `-m`.
- Or skip the checkout entirely: give it a **git URL** and it clones the repo into a persistent
  *instance* and works there — `sandbox claude-code git@github.com:me/app.git`.

## Install

The launcher is a Go program (Go 1.27 or later, no dependencies beyond the standard library). `make`
builds a statically linked binary with `apps/` (each app's `Dockerfile` and files) embedded in it, so
it is portable: copy it anywhere. At run time it unpacks the apps to
`~/.cache/app-sandbox/apps/<version>/`, and replaces older versions there.

```sh
git clone <this repo> ~/Documents/code/app-sandbox   # or just have the directory
make -C ~/Documents/code/app-sandbox                 # builds ./app-sandbox
install ~/Documents/code/app-sandbox/app-sandbox ~/.local/bin/sandbox
```

Run `make` again after pulling changes, including changes under `apps/`, which only reach the
binary through a rebuild; `make test` runs the tests. Plain `go build` fails: the embedded
`internal/assets/apps.tar` is made by `make`.

The first run builds the image automatically (a few minutes — it downloads ~600MB of toolchains).
You can also build it explicitly:

```sh
sandbox claude-code --build --no-run
```

## Upgrading from claude-sandbox

This launcher used to be `claude-sandbox`. Every generic name changed to `app-sandbox`, with no
fallback to the old ones, so carry your state over by hand once:

```sh
mv ~/.local/share/claude-sandbox ~/.local/share/app-sandbox     # profiles, bindings, instances
mv ~/.config/claude-sandbox ~/.config/app-sandbox               # profile configs, allowlist, netrc
rm -rf ~/.cache/claude-sandbox                                  # unpacked apps, recreated on demand
docker network rm claude-sandbox-br-sandbox                     # one per bridge you used
sandbox claude-code --build --no-run                            # the image user and home changed
sandbox firefox --build --no-run
docker rmi claude-sandbox:latest claude-sandbox-firefox:latest  # optional
```

- Environment variables: `CLAUDE_SANDBOX_*` is now `APP_SANDBOX_*`, except `CLAUDE_SANDBOX_IMAGE`,
  which is `APP_SANDBOX_CLAUDE_CODE_IMAGE`.
- Images are `app-sandbox-claude-code:latest` and `app-sandbox-firefox:latest`, docker networks
  `app-sandbox-<bridge>`, and the container user is `sandbox` with home `/home/sandbox`. Docker
  allows one network per bridge, so the old network has to go before the new one can be created;
  the launcher says so if you forget.
- The status line helper is `app-sandbox-statusline` and reads `$APP_SANDBOX_FLAGS`.

## Usage

```sh
cd ~/some/project
sandbox claude-code                      # interactive Claude Code, project mounted at /projects/project
sandbox claude-code --resume             # pick up a session from an earlier container
sandbox claude-code -c                   # continue the most recent one
sandbox claude-code -p 'explain this repo'
sandbox claude-code --yolo               # adds --dangerously-skip-permissions
sandbox claude-code --shell              # interactive bash instead, same mounts
```

Or point it at a repo you have not checked out:

```sh
sandbox claude-code git@github.com:me/app.git     # clone -> /projects/app, Claude starts there
sandbox claude-code app                           # re-enter that clone later
sandbox claude-code --pull app --resume           # fast-forward it, then resume the session
```

Anything the launcher does not recognise is forwarded verbatim to `claude`, so every Claude Code
flag works. Use `--` to stop launcher parsing explicitly.

### Options

| Flag | Meaning |
|---|---|
| `-m, --mount DIR[:NAME]` | Also mount `DIR` at `/projects/NAME` (default `NAME` = basename). Repeatable. Each extra mount is passed to Claude as `--add-dir`. |
| `-w, --workdir NAME` | Name for the `$PWD` mount (default: basename of `$PWD`). |
| `--profile NAME` | Use [profile](#profiles) `NAME` (default `default`; on a terminal, without it, you are [asked](#profiles)): its own login, settings and history, and its own bridge and allowed exits if [configured](#per-profile-network). Every app has this; it may also come before the app's name, `sandbox --profile work claude-code`. |
| `--rebind` | Accept the current exit city for a profile bound to another. |
| `--list-profiles` | List profiles, their bridges and bound cities and exit. Before the app's name (`sandbox --list-profiles`), across every app. |
| `--git` | Forward `$SSH_AUTH_SOCK`, letting the sandbox reach git remotes, plus the `--git-ro` netrc if one exists. Off by default — see [No remote writes by default](#no-remote-writes-by-default). |
| `--git-ro[=FILE]` | Forward a netrc holding a token you scoped to reads on the forge instead: fetch, `go mod download` and `uv sync` work, push is refused. See [Reads without writes](#reads-without-writes). |
| `--ssh-hosts H[,H...]` | Make ssh hosts usable in the sandbox. Each is resolved with `ssh -G` on the host (HostName, User, Port) into a generated minimal ssh config. Identity files that exist are loaded into a dedicated `ssh-agent` holding only those keys and its socket is forwarded; the key files are never mounted. Shown in the status line as `ssh(hosts)` and, when keys were loaded, `identities(paths)`. Repeatable; not combinable with `--git`. |
| `--yolo` | Add `--dangerously-skip-permissions`. |
| `--shell` | Start `bash -l` instead of `claude`. |
| `-e, --env VAR[=VALUE]` | Pass an environment variable through. Repeatable. |
| `--net MODE` | Docker network mode (`none` for an offline container). Replaces the host bridge below. |
| `--bridge NAME` | Host bridge interface to attach to (default `br-sandbox`, `APP_SANDBOX_BRIDGE`). The launcher creates a non-masquerading docker network on it if missing, adopting the bridge's own IPv4 subnet (if it has several addresses, `APP_SANDBOX_BRIDGE_IP_RANGE` or the override picks one; override: `APP_SANDBOX_BRIDGE_SUBNET`) with the bridge address as gateway (a [profile](#per-profile-network) can name its own bridge and these settings), sets `gateway_mode_ipv4=routed` (`APP_SANDBOX_BRIDGE_GATEWAY_MODE`; without it docker drops replies routed in from the egress), and refuses an existing network whose subnet or mode differs; the bridge is expected to route to an egress interface itself. On by default. |
| `--no-bridge` | Use docker's own default bridge network instead. |
| `--no-ip-check` | Skip the exit-IP check. By default the launcher asks `ip-api.com` from a throwaway container on the sandbox network and refuses to start unless the exit IP is in the allowlist and geolocates to the city listed for it (`APP_SANDBOX_ALLOWED_IPS`, comma separated `ip=city`, else the profile's `allow` entries, else `~/.config/app-sandbox/allowed-ips`, one `ip=city` per line, IP or IPv4 CIDR; fails closed if empty). A mismatch prints the actual city. On success `TZ` is set to the exit city's timezone; a missing or unknown zone also refuses to start. Skipped under `--net none`. |
| `--image TAG` | Image to use (default `app-sandbox-claude-code:latest`). |
| `--build` | (Re)build the image first — this is how you update Claude Code. |
| `--no-run` | With `--build`: build only. |
| `--docker-arg ARG` | Extra raw `docker run` argument. Repeatable. |

Repo instances:

| Flag | Meaning |
|---|---|
| `<repo-url> [id]` | Clone the repo into an instance and work there. Default `id` is the repo name. |
| `-i, --instance ID` | Select an existing instance unambiguously. |
| `--repo URL` | Give the repo URL unambiguously (skips URL detection). |
| `--branch NAME` | Branch to check out. Initial clone only. |
| `--pull` | Fetch and fast-forward before starting. Refuses a dirty, detached or diverged tree. |
| `--list-instances` | List instances and exit. |
| `--rm-instance ID` | Delete an instance and exit. Refuses to drop uncommitted or unpushed work unless `--force`. |
| `--force` | With `--rm-instance`: delete anyway. |

Also read from the environment: `APP_SANDBOX_CLAUDE_CODE_IMAGE`, `APP_SANDBOX_NET`,
`APP_SANDBOX_PROFILE`, `APP_SANDBOX_INSTANCE_ROOT`,
`APP_SANDBOX_NETRC`, `APP_SANDBOX_BRIDGE`, `APP_SANDBOX_BRIDGE_SUBNET`,
`APP_SANDBOX_BRIDGE_IP_RANGE`, `APP_SANDBOX_BRIDGE_GATEWAY_MODE`, `APP_SANDBOX_ALLOWED_IPS`, `APP_SANDBOX_ALLOWED_IPS_FILE`.
Each of them wins over the profile's [config](#per-profile-network); a flag wins over each of them.

### Mounting extra directories

```sh
sandbox claude-code -m ~/Documents/code/shared-lib -m ~/notes:docs
```

gives you `/projects/shared-lib` and `/projects/docs` next to the project, both already added to
Claude's allowed directories. Two mounts that would land on the same name are rejected rather than
silently merged — disambiguate with `:NAME`.

## No remote writes by default

`$SSH_AUTH_SOCK` is not forwarded unless you ask for it with `--git`. Without it there is no
credential in the container at all — `~/.git-credentials` and `~/.config/gh` are not mounted, so the
`store` and `gh` helpers your `~/.gitconfig` names find nothing to hand over. Pushing is not
blocked, it is simply impossible: nothing in there can authenticate.

That is the point of putting the boundary here rather than anywhere more convenient. A `pre-push`
hook loses to `--no-verify`, a `remote.pushurl` loses to `git push <url> HEAD`, and a deny rule in
`settings.json` loses to the fact that the sandbox's Claude config is a read-write mount (and to
`--yolo`). Anything with a shell in the container can undo all three. It cannot conjure a key.

So the review gate is real: Claude commits, you read the diff on the host, and you push. What the
diff cannot show you is `.git/config` and `.git/hooks`, which name commands that host git runs —
so those two are mounted read-only, in the project and in every `-m` mount that is a repo, and
the launcher's own host git (`--pull`, `--list-instances`, `--rm-instance`) ignores hooks and
`core.fsmonitor` regardless. The cost is that `git config` writes fail in the sandbox
(`git remote add`, `git push -u`); do those on the host.

```sh
sandbox claude-code fix-42                       # works, commits, cannot push
cd ~/.local/share/app-sandbox/instances/fix-42
git log -p origin/main..                    # read what it did
git push
```

Instances make this the path of least resistance, because cloning and `--pull` already run on the
host with host git — the normal flow never wanted a credential inside the container.

```sh
sandbox claude-code --pull fix-42                # host git fetches; the sandbox just works on the tree
```

`--git` forwards the agent again, for when you actually want Claude fetching and pushing:

```sh
sandbox claude-code --git                        # remotes reachable, pushes allowed
```

It is all-or-nothing for the key it holds, and that is not an oversight: the agent signs the ssh
handshake and never learns which git command follows, so "forward it for `fetch` but not for `push`"
does not exist at that layer.

### Reads without writes

The split does exist one layer down, at the credential. `--git-ro` forwards a netrc holding a token
whose scope *on the forge* is read-only:

```sh
mkdir -p ~/.config/app-sandbox
install -m 600 /dev/null ~/.config/app-sandbox/netrc
cat >> ~/.config/app-sandbox/netrc <<'EOF'
machine github.com login x-access-token password github_pat_...
EOF

sandbox claude-code --git-ro                     # fetch and `go mod download` work, push 403s
```

On GitHub that means a fine-grained PAT with **Contents: Read-only**, or a GitHub App installation
token with the same permission. A classic PAT is not an option: its `repo` scope carries write and
there is no read-only equivalent. Other forges have their own — a GitLab project access token with
`read_repository`, a Gitea or Forgejo token scoped to `read:repository`. Anything your forge scopes
to reads will do. Use `--git-ro=FILE` or `$APP_SANDBOX_NETRC` to keep the file elsewhere — it
must be mode `600`, because it is a bearer token in cleartext.

Read-only *deploy* keys are the other shape of this, but they are SSH and so do not belong in a
netrc. To use one, load it into an agent of its own and forward that with `--git` instead
(`ssh-agent -a /run/user/$(id -u)/ro.sock`, `ssh-add` the key, then run with `SSH_AUTH_SOCK` set to
it). Same boundary, different transport; one caveat is that several deploy keys in one agent
disambiguate badly, since the forge picks a key before it knows which repo you want.

Be clear about where the boundary is. The launcher is not enforcing anything here: it decides
*which* credential goes in, and the forge decides what that credential can do. Put a
write-capable token in that file and the sandbox can push, with nothing to stop it. That is a
weaker guarantee than the default (where no credential exists at all) and a different one from
`--git` (where the guarantee is that you asked for writes). It is the right trade when the sandbox
genuinely needs to read private code — most often a Go module graph.

Both halves of that are handled. Go reads netrc natively, since `GOAUTH` defaults to it. git does
not, and Debian ships `contrib/credential/netrc` as an empty directory, so the image carries
`git-credential-netrc-ro` and registers it in `/etc/gitconfig`. With no netrc mounted it finds
nothing and git falls through, which is exactly the default sandbox's behaviour.

uv reads it too, and needed nothing wired up for either half: netrc is always on as a credential
source for indexes, and for a `git+https://` dependency uv asks the git credential helper — the same
`netrc-ro`. What does *not* cross is host-global uv config. An index declared in
`~/.config/uv/uv.toml`, or in `$UV_INDEX` on the host, is invisible in here, the same way the host's
go env file is. Unlike `GOPRIVATE` the launcher does not paper over that, because the usual place to
declare a private index is the project's own `pyproject.toml`, which is mounted with the project and
so needs no help; for a host-global one, pass it through with `-e`.

One netrc gotcha, because it bites the two halves differently: if your forge listens on a
non-default port, put the port in the machine name.

```
machine forge.corp:3000 login bot password <read-only token>
```

Go matches netrc against the URL's `host:port` verbatim, so on such a forge that is the only
spelling it will use. The bundled git helper prefers it too and falls back to the bare host, so a
port-less entry still works for git on its own — but only for git. On `:443`, which is every hosted
forge, `machine github.com` is all you need.

`GOPRIVATE`, `GONOPROXY` and `GONOSUMDB` are resolved on the host with `go env` and forwarded, for
the same reason the git identity is: they live in the host's go env file, which is not mounted, so
in the container they would read empty and a private module path would be looked up on
`proxy.golang.org` — which 404s, having first been told the path. If the project is a Go module and
none of the three is set anywhere, the launcher says so rather than letting you find out from a
build failure:

```sh
go env -w GOPRIVATE='github.com/acme/*'     # on the host, once
```

`--git` forwards that netrc too, when it exists at the default location (`$APP_SANDBOX_NETRC`
or `~/.config/app-sandbox/netrc`), so https remotes and private Go and uv dependencies keep
working alongside the ssh agent. It goes through the same checks — a netrc that is malformed or not
mode `600` stops the run — and with none there `--git` simply forwards the agent alone.

`--git` and `--git-ro` are refused together. One says "it can push", the other says "it cannot";
together they mean the first.

Two things none of this does. It bans writes to git remotes, not exfiltration: a container with a
network still has `curl`. Use `--net none` if that is the requirement. And it says nothing about
what Claude does to the tree you mounted — that is what the commit-then-review step is for.

## Working on a repo you don't have checked out

Pass a git URL instead of standing in a directory:

```sh
sandbox claude-code git@github.com:me/app.git            # -> /projects/app
sandbox claude-code git@github.com:me/app.git fix-42     # same repo, a second instance
```

The clone lands in `~/.local/share/app-sandbox/instances/<id>`
(`$APP_SANDBOX_INSTANCE_ROOT`, or `$XDG_DATA_HOME/app-sandbox/instances`) and is mounted at
`/projects/<id>`. `$PWD` is **not** mounted in this mode — the clone is the project, so it does not
matter where you launched from. Add the current directory back with `-m .` if you want it.

The **instance id** is the handle. It is the directory name, the in-container path, and therefore
Claude's session key, so re-entering picks up where you left off:

```sh
sandbox claude-code fix-42               # reattach; the tree is exactly as you left it
sandbox claude-code fix-42 --resume      # ...including the conversation
sandbox claude-code --pull fix-42        # fetch + fast-forward first
sandbox claude-code --list-instances
sandbox claude-code --rm-instance fix-42
```

Re-entering never touches your working tree. `--pull` is the only thing that does, and it is timid
on purpose: fast-forward or nothing. It refuses a dirty tree, a detached HEAD, an unfinished
rebase or merge, and a branch that has diverged — for any of those, fix it yourself in
`sandbox claude-code --shell fix-42`.

**Cloning happens on the host**, with host git. It has to: your `~/.ssh/config` host aliases,
`known_hosts` and credential helpers live there and none of them exist inside the image. A useful
side effect is that `--net none` still gets you a fully populated tree to work on offline.

Positional arguments are only inspected *before* the first argument forwarded to Claude, so nothing
gets eaten:

```sh
sandbox claude-code -p 'https://example.com/a/b is down'   # a prompt, not a clone
sandbox claude-code --model opus                           # 'opus' is never an instance id
sandbox claude-code 'explain this repo'                    # no such instance -> a prompt
```

A bare word is only treated as an instance id if that instance already exists. Use `-i ID` and
`--repo URL` when you want to be explicit.

## How `--resume` survives ephemeral containers

Claude Code keys session history off the absolute working directory: the profile's `.claude/projects/` contains
one directory per project, named by the path with `/` replaced by `-`. Because the launcher always
mounts the project at the same in-container path, every run of the same project resolves to the same
key — `/projects/myapp` → `projects/-projects-myapp/` — and that directory lives on the host, so
the next container sees the previous one's sessions.

Prompt history (up-arrow) is global, in `history.jsonl`, which is inside the same mount.

History is per profile: `--profile work` has its own sessions, login and prompt history.

Sessions from the host's `~/.claude/projects/`, or from the pre-profile sandbox config
(`~/.local/share/claude-sandbox/claude/projects/`, which is no longer read), can be carried over by
copying the `-projects-*` directories into
`~/.local/share/app-sandbox/profiles/claude-code/<profile>/.claude/projects/`.

**The mount name is the project identity, not the host path.** Two different host directories with
the same basename share session history. Pass `-w othername` (or `-m dir:othername`) when you want
them kept apart.

A repo instance works the same way, with the instance id in place of the mount name:
`/projects/fix-42` → `projects/-projects-fix-42/`. Since the clone persists too, both
halves of a session — the tree and the conversation — survive the container.

## What's in the image

Debian trixie, plus:

- **Claude Code** — native binary, checksum-verified against the release manifest, at a pinnable
  version (`--build-arg CLAUDE_VERSION=2.1.267`; defaults to `stable`)
- **Node.js** 24.x LTS, npm
- **Python** 3.13 + venv/pip
- **uv** 0.12 — `uv` and `uvx`. It replaces `pipx`, which is no longer installed; `uv tool install`
  puts its shims in the same `~/.local/bin`
- **Go** 1.27
- **Ruby** 3.3
- **C/C++** — gcc, g++, gdb, clang, clangd, lldb, cmake, ninja, pkg-config
- **Ansible** 14 — the full collection bundle, plus ansible-lint, molecule, ansible-navigator and
  yamllint, sharing one venv at `/opt/uv/tools/ansible` with the entry points symlinked onto
  `PATH`. Easily the largest thing in the image
- **Playwright** 1.57 — the CLI and Node module, with Chromium and Firefox in
  `/opt/playwright-browsers`. Chromium needs `--no-sandbox` unless the launcher has `--containers`
- git, git-lfs, gh, openssh-client, ripgrep, fd, jq, curl/wget, and the usual shell tools
- `git-credential-netrc-ro`, registered in `/etc/gitconfig` — the git half of
  [`--git-ro`](#reads-without-writes), and inert without a netrc to read

Auto-update is disabled (`DISABLE_AUTOUPDATER=1`). The config dir outlives every container, so an
in-container update would churn it and re-download the binary on every run. The image is the update
unit — `sandbox claude-code --build` pulls the current release.

## Host integration

- `~/.gitconfig` is mounted read-only.
- `$SSH_AUTH_SOCK` is **not** forwarded unless you pass `--git`, so by default the sandbox cannot
  reach a remote at all — see [No remote writes by default](#no-remote-writes-by-default).
- Ansible's ssh transport rides that same boundary: with no agent forwarded it reaches
  `connection: local` hosts and nothing else. `--git` forwards the agent for both at once — there is
  no giving it to `ansible-playbook` while withholding it from `git push`. Inventories need real
  hostnames either way, since `~/.ssh/config` is not mounted and its aliases do not resolve in here.
- `~/.config/app-sandbox/netrc` is mounted read-only at `~/.netrc`, but only under `--git-ro`, or
  under `--git` when it exists.
  git, Go and uv all read it there. `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB` are resolved with host `go env`
  and forwarded alongside it — see [Reads without writes](#reads-without-writes).
- `~/.ssh/known_hosts` is mounted read-only, so `--git` pushes pass host-key verification.
  `~/.ssh/config` is deliberately *not* mounted — it names key files, agents and `ProxyJump` hosts
  that do not exist in the container (which is also why instances are cloned on the host). For a
  host you have never connected to, pass
  `-e GIT_SSH_COMMAND='ssh -o StrictHostKeyChecking=accept-new'`.
  `--ssh-hosts` adds a generated config for the listed hosts only (see the options table).
- `/etc/localtime` is mounted read-only so timestamps match the host.
- `TERM` and `COLORTERM` are passed through. `TZ` is set from the exit city when the IP check runs, else passed through.
- **Git identity** is resolved on the host for the current directory and forwarded as
  `GIT_AUTHOR_*` / `GIT_COMMITTER_*`. This matters if your identity comes from an
  `includeIf "gitdir:~/..."` block: that condition can never match inside the container, where repos
  live under `/projects`. Resolution needs the project to be a repo; if it isn't, no identity is
  forwarded — set one with `-e GIT_AUTHOR_NAME=... -e GIT_AUTHOR_EMAIL=...`. Values you pass with
  `-e` always win over the launcher's own.

  A repo instance also lives outside every path a `gitdir:` condition knows about, so an identity
  defined that way disappears there and the launcher warns you. Key it off the remote instead, which
  works identically on the host and in the sandbox (git ≥ 2.36):

  ```gitconfig
  [includeIf "hasconfig:remote.*.url:git@github.com:acme/**"]
      path = ~/.gitconfig-acme
  ```

## Profiles

Every app keeps its persistent config in a named profile, `--profile NAME` (default `default`, or
`$APP_SANDBOX_PROFILE`). A profile is a directory holding the config entries the app declares
(its `Profile()`), each bind-mounted read-write at the same path under the container's home:

| App | Entries |
|---|---|
| `claude-code` | `~/.claude/`, `~/.claude.json` (login, settings, plugins, session and prompt history) |
| `firefox` | `~/profile/` (the Firefox profile) |
| `exec` | `~/.config/`, `~/.local/share/`, `~/.local/state/` (whatever the program keeps there) |

A profile *name* is shared by every app: `work` is one network identity, whose bridge, allowed
exits and bound city apply to `claude-code` and `firefox` alike, while each app keeps its own data.

```
~/.local/share/app-sandbox/profiles/<app>/<name>/   # the entries; created mode 700 on first use
~/.local/share/app-sandbox/bindings/<name>.city     # the exit city it is bound to, for every app
~/.config/app-sandbox/profiles/<name>.conf          # its bridge and allowed exits (optional)
```

```sh
sandbox --profile work claude-code          # a second login and history, next to the default one
sandbox claude-code --profile work          # the same
sandbox --list-profiles                     # every name: bridge, bound city, apps with data
sandbox firefox --profile work --rebind     # accept the current exit city
```

Started on a terminal with neither `--profile` nor `$APP_SANDBOX_PROFILE`, any app asks which
profile to use, inline (no full-screen takeover; each answer collapses to one line):

```
? Profile for claude-code: work
```

The list shows every name with its bridge, bound city and apps, `default` preselected, and
`+ new profile…` last, which asks for the name, the bridge (the host's bridges are discovered;
the default writes no key, `Other…` takes any interface name), the subnet when that bridge has
several, and the allowed exits, then offers to write
`~/.config/app-sandbox/profiles/<name>.conf` (mode 600, never over an existing one). Ctrl-C ends
with status 130. Without a terminal (pipes, scripts) nothing is asked and `default` is used.

The allowed exits are typed (`ip=city`, comma separated), left to the allowed-ips file, or, for a
bridge on this host, discovered: only when you choose that does the survey touch docker or the
network. It builds the image if missing, creates the bridge's docker network, and asks ip-api.com
from a throwaway container on it, as the start-up check does. Two checks that agree are the one
exit; if they differ it keeps checking until 3 in a row bring no new IP (20 at most, within the
free endpoint's limit), and the set it found is filled in for you to edit and confirm.

- **A profile is bound to the exit city of its first run**, by whichever app, and refused from any
  other city until `--rebind`. The record lives outside the profile, so the sandbox cannot rewrite
  it. The binding is written last, so a run refused for any other reason never binds a profile.
  Per-app records from before names were shared (`bindings/<app>/<name>`) are still honoured; the
  first run that matches one copies it to the shared record, after which the shared one decides.
- A bound profile is also refused when no exit city was checked (`--no-ip-check`, or `--net` with
  the check off), except under `--net none`, where nothing can leave. A profile used without a
  check stays unbound until its first checked run.
- Firefox profiles are exclusive: a second container on the same profile is refused (found by the
  `sandbox.app`/`sandbox.profile` labels every container carries). Claude Code profiles are not, so
  a `--shell` next to a running session works.
- Profiles start empty; nothing is migrated from the earlier `claude/`, `claude.json` and
  `firefox/` directories under `~/.local/share/claude-sandbox/`.

### Per-profile network

So that `--profile` is the only argument a run needs, a profile can carry its own bridge and
allowlist in `~/.config/app-sandbox/profiles/<name>.conf`:

```
# ~/.config/app-sandbox/profiles/work.conf
bridge = br-nyc                     # like --bridge
bridge-subnet = 10.20.0.0/24        # like APP_SANDBOX_BRIDGE_SUBNET (optional)
bridge-ip-range = 10.20.0.128/25    # like APP_SANDBOX_BRIDGE_IP_RANGE (optional)
bridge-gateway-mode = routed        # like APP_SANDBOX_BRIDGE_GATEWAY_MODE; empty = docker's default
allow = 203.0.113.0/24=New York     # repeatable; replaces the global allowlist for this profile
allow = 198.51.100.7=Newark
```

- Precedence, highest first: flags (`--bridge`, `--net`, `--no-bridge`, `--no-ip-check`), then the
  environment (`APP_SANDBOX_BRIDGE*`, `APP_SANDBOX_ALLOWED_IPS`, an explicit
  `APP_SANDBOX_ALLOWED_IPS_FILE`, `APP_SANDBOX_NET`), then this file, then the defaults. The
  launcher prints what the file set, and marks what was overridden.
- Each bridge gets its own docker network, `app-sandbox-<bridge>`, created as described under
  `--bridge`.
- The file is on the host and never mounted, so the sandbox cannot loosen its own seal. For the same
  reason it fails closed: an unknown key, a malformed `allow`, a key given twice or a file writable
  by group or others stops the run. No file means no overrides.

## Other apps: `sandbox <app>`

The seal — host bridge, exit-IP/city allowlist, `TZ` from the exit city, `--pids-limit` — lives in
`internal/launcher` and `internal/seal`, and profiles in `internal/profile`; both are the same for
every app. An app is an implementation of `launcher.App` (`internal/apps/<name>/`), registered in
`internal/apps/apps.go`, plus a directory `apps/<name>/` holding its `Dockerfile` and any files it
mounts. The contract is documented on `launcher.App` in `internal/launcher/launcher.go`.

`go test ./...` runs the launcher's tests; the in-image helpers are a module of their own,
`apps/claude-code/helpers` (`cd apps/claude-code/helpers && go test ./...`).

### Firefox

```sh
sandbox firefox --build --no-run          # once
sandbox firefox                           # profile "default", see Profiles
sandbox firefox --profile work --audio --gpu
sandbox firefox -- --private-window       # everything after -- goes to firefox
```

- The seal cannot be disabled: `--no-ip-check`, `--no-bridge`, `--net none` and a `--docker-arg --network`
  are refused. Nothing here changes the exit-IP check itself.
- The display is the **host's Wayland socket**, mounted into the container. A Wayland client can do
  whatever your compositor lets any client do, so this is weaker than a nested display; the status
  line says `display:wayland`.
- Firefox's own content sandbox needs user namespaces, which docker's default seccomp profile refuses.
  The default is `apps/firefox/seccomp.json`: docker's default profile plus `unshare`, `clone` and
  `chroot` (`ff-sandbox:seccomp`), with AppArmor on and no capabilities. `mount`, `setns`, `bpf` etc. stay
  denied, but a process can now create user namespaces, so the kernel attack surface it reaches grows.
  Regenerate with `apps/firefox/update-seccomp.sh`. `--seccomp-unconfined` drops seccomp and AppArmor
  instead; `--no-content-sandbox` keeps docker's default profile and turns Firefox's sandbox off.
- No capabilities, `no-new-privileges`; `$HOME` is a tmpfs, so only the profile survives the container.
  Nothing of ours is written into the profile: the settings below are default-branch prefs mounted from
  `apps/firefox/sandbox-prefs.js`.
- **Looking like an average machine, with the clock in the exit city.** Only Firefox settings, no injected
  JavaScript. `privacy.fingerprintingProtection` with `overrides = "+AllTargets,-JSDateTimeUTC"` turns on every
  resist-fingerprinting spoof (Windows UA/platform, core count, screen and pixel ratio, WebGL strings, locale,
  timer precision, ...) except the UTC clock; full `privacy.resistFingerprinting` would force UTC and ignore the
  overrides, so it stays off. Plus letterboxing, `privacy.spoof_english=2` (Accept-Language `en-US, en`),
  WebRTC to the default address only and geolocation off. Tag `fp:fpp`.
- **Fonts.** On Debian Firefox cannot tell which distro fonts are standard (`Linux Unknown` in `about:support`),
  so its font-visibility spoofing does nothing and pages see every installed font. The image therefore installs
  Microsoft's core fonts (Arial, Times New Roman, Courier New, Verdana, Georgia, ...) from debian contrib; the
  build downloads them under Microsoft's EULA, which building accepts for you (`APP_SANDBOX_MSCOREFONTS=0` at
  `--build` skips them). A real Windows machine also has Segoe UI, Calibri, Consolas and others that are not freely
  licensed and are not fetched: point `--fonts-dir` at fonts from a Windows install you own (tag `fonts:own`).
  Without them the profile is closer to average, not average. Not covered: TCP/IP and TLS/HTTP2 fingerprints,
  the real GPU behind WebGL, Linux-only fonts that remain (DejaVu, Noto, Liberation).
- One container per profile.

### Any host program: `sandbox exec`

```sh
sandbox exec --build --no-run                       # once: a small image, the seal's curl and tzdata
sandbox exec -- python3 script.py                   # $PWD at /projects/<name>, the working directory
sandbox exec --profile work curl -sI https://example.com
sandbox exec -m ~/Videos --wayland --gpu --audio mpv /projects/Videos/x.mkv
sandbox exec --ro ~/.local/share/pipx -- ~/.local/bin/black .
```

- The program is looked up on your `$PATH` and run **from the host's own `/usr` and `/opt`**, which are
  mounted read-only at the same paths over a minimal image. It therefore runs against the host's
  libraries, and so does anything it starts: a script's interpreter, a shell's commands. The image
  only contributes `/etc/passwd` and `/etc/group` (the container user, `HOME=/home/sandbox`), a static
  `tini` as init in `/sandbox`, and the curl and tzdata the seal checks with before the host mounts.
- From the host's `/etc`, only `ld.so.cache`, `ssl`, `ca-certificates`, `pki`, `fonts`, `xdg`,
  `gtk-3.0`, `mime.types`, `protocols`, `services`, `terminfo`, `alternatives` and `localtime`. Nothing
  else, so no `/etc/shadow`, ssh config or credentials.
- It needs a **merged-usr** host, where `/bin`, `/sbin`, `/lib` and `/lib64` are symlinks into `/usr`.
  On a split-usr host the launcher refuses before docker is touched.
- **Your home is not mounted.** `~` is a tmpfs; `~/.config`, `~/.local/share` and `~/.local/state` are
  the profile's, so a program's settings persist per profile and never touch the host's. A program that
  lives outside `/usr` and `/opt` (`~/.local/bin`, `~/go/bin`) is mounted alone, read-only, with a
  warning: what it needs from around it (a venv, a toolchain) takes `--ro PATH`, which mounts `PATH`
  read-only at the same path. One that lives in `$PWD` runs from the project mount.
- The first argument that is not an option is the program; everything after it is the program's own.
  `$PATH` in the container is yours, minus directories that are not mounted. `LANG` and `LC_*` are passed
  through.
- `-m`, `-w`, `--wayland`, `--gpu` and `--audio` work as in the other apps. Unlike Firefox, `exec` lets you
  turn off parts of the seal (`--no-ip-check`, `--net none`): it is a general tool.
- No capabilities, `no-new-privileges`. That also makes the host's setuid binaries (`sudo`, `su`,
  `ping` on some hosts) unable to gain anything. Docker's default seccomp profile applies, so a program
  that needs user namespaces (a browser's own sandbox, `bwrap`) does not get them.

## Caveats

- The host's `~/.claude` and `~/.claude.json` are **not** mounted. They name hooks, MCP servers and
  a status line that the host's `claude` runs, so a sandbox that could write them could run
  commands on the host. The sandbox has its own config instead, in its [profile](#profiles), with
  its own login, settings, plugins and history.
- The default container has no capabilities and `no-new-privileges`, so setuid binaries do nothing.
  `--containers` cannot have either, since rootless podman needs setuid `newuidmap`. Both modes cap
  processes at 4096 (`--docker-arg --pids-limit=N` to change it).
- The status line only chains to a `statusLine` in the sandbox's user-level `settings.json`, never
  one from the project's `.claude/`.
- **Instances are persistent state**, and the `--rm` promise above does not cover them: the clones
  outlive every container and are yours to manage with `--list-instances` / `--rm-instance` (or
  `rm -rf` on the directory). Two repos with the same basename need an explicit id — the launcher
  refuses to reuse an instance whose `origin` is a different repo rather than silently merging them.
- Only mounted directories are reachable. Everything else the container writes disappears on exit,
  including anything installed with `apt`, `npm -g`, `pip`, `uv tool install`, or `go install`.
  Add it to `apps/claude-code/Dockerfile` if you need it to stick.
- The image is built for the uid:gid of whoever ran `--build`. On a machine with several users, each
  needs their own build (`--image app-sandbox-claude-code:alice`); the launcher warns when the ids don't match
  and keeps going — files stay correctly owned, the container user just has no name.
