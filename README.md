# claude-sandbox

Run Claude Code inside a throwaway Docker container, without it feeling like one.

- The current directory is mounted at `/projects/<name>` and becomes the working directory.
- The container runs as **your** uid:gid, so files Claude writes stay owned by you — no root-squashed
  permissions to clean up afterwards.
- Containers are `--rm` and store nothing. All state lives in the host's `~/.claude` and
  `~/.claude.json`, which are bind-mounted in — so `claude-sandbox --resume` works across containers,
  and you never have to log in again inside one.
- **No git credential is forwarded**, so the sandbox cannot push. Review the diff on the host and
  push from there, or pass `--git` to hand it the ssh agent.
- Extra directories can be mounted alongside the project with `-m`.
- Or skip the checkout entirely: give it a **git URL** and it clones the repo into a persistent
  *instance* and works there — `claude-sandbox git@github.com:me/app.git`.

## Install

```sh
git clone <this repo> ~/Documents/code/claude-sandbox   # or just have the directory
ln -s ~/Documents/code/claude-sandbox/claude-sandbox ~/.local/bin/claude-sandbox
```

The first run builds the image automatically (a few minutes — it downloads ~500MB of toolchains).
You can also build it explicitly:

```sh
claude-sandbox --build --no-run
```

## Usage

```sh
cd ~/some/project
claude-sandbox                      # interactive Claude Code, project mounted at /projects/project
claude-sandbox --resume             # pick up a session from an earlier container
claude-sandbox -c                   # continue the most recent one
claude-sandbox -p 'explain this repo'
claude-sandbox --yolo               # adds --dangerously-skip-permissions
claude-sandbox --shell              # interactive bash instead, same mounts
```

Or point it at a repo you have not checked out:

```sh
claude-sandbox git@github.com:me/app.git     # clone -> /projects/app, Claude starts there
claude-sandbox app                           # re-enter that clone later
claude-sandbox --pull app --resume           # fast-forward it, then resume the session
```

Anything the launcher does not recognise is forwarded verbatim to `claude`, so every Claude Code
flag works. Use `--` to stop launcher parsing explicitly.

### Options

| Flag | Meaning |
|---|---|
| `-m, --mount DIR[:NAME]` | Also mount `DIR` at `/projects/NAME` (default `NAME` = basename). Repeatable. Each extra mount is passed to Claude as `--add-dir`. |
| `-w, --workdir NAME` | Name for the `$PWD` mount (default: basename of `$PWD`). |
| `--git` | Forward `$SSH_AUTH_SOCK`, letting the sandbox reach git remotes. Off by default — see [No remote writes by default](#no-remote-writes-by-default). |
| `--yolo` | Add `--dangerously-skip-permissions`. |
| `--shell` | Start `bash -l` instead of `claude`. |
| `-e, --env VAR[=VALUE]` | Pass an environment variable through. Repeatable. |
| `--net MODE` | Docker network mode (default `bridge`; `none` for an offline container). |
| `--image TAG` | Image to use (default `claude-sandbox:latest`). |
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

Also read from the environment: `CLAUDE_SANDBOX_IMAGE`, `CLAUDE_SANDBOX_NET`,
`CLAUDE_SANDBOX_CONFIG_DIR`, `CLAUDE_SANDBOX_CONFIG_JSON`, `CLAUDE_SANDBOX_INSTANCE_ROOT`.

### Mounting extra directories

```sh
claude-sandbox -m ~/Documents/code/shared-lib -m ~/notes:docs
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
`~/.claude/settings.json` loses to the fact that `~/.claude` is a read-write mount (and to
`--yolo`). Anything with a shell in the container can undo all three. It cannot conjure a key.

So the review gate is real: Claude commits, you read the diff on the host, and you push.

```sh
claude-sandbox fix-42                       # works, commits, cannot push
cd ~/.local/share/claude-sandbox/instances/fix-42
git log -p origin/main..                    # read what it did
git push
```

Instances make this the path of least resistance, because cloning and `--pull` already run on the
host with host git — the normal flow never wanted a credential inside the container.

```sh
claude-sandbox --pull fix-42                # host git fetches; the sandbox just works on the tree
```

`--git` forwards the agent again, for when you actually want Claude fetching and pushing:

```sh
claude-sandbox --git                        # remotes reachable, pushes allowed
```

It is all-or-nothing on purpose, not an oversight: the agent signs the ssh handshake and never
learns which git command follows, so "forward it for `fetch` but not for `push`" does not exist. If
you want reads in the sandbox and writes only outside, give it a credential the *forge* restricts —
a read-only deploy key or a fine-grained token with `Contents: Read` — in an agent of its own.

Two things this does **not** do. It bans writes to git remotes, not exfiltration: a container with a
network still has `curl`. Use `--net none` if that is the requirement. And it says nothing about
what Claude does to the tree you mounted — that is what the commit-then-review step is for.

## Working on a repo you don't have checked out

Pass a git URL instead of standing in a directory:

```sh
claude-sandbox git@github.com:me/app.git            # -> /projects/app
claude-sandbox git@github.com:me/app.git fix-42     # same repo, a second instance
```

The clone lands in `~/.local/share/claude-sandbox/instances/<id>`
(`$CLAUDE_SANDBOX_INSTANCE_ROOT`, or `$XDG_DATA_HOME/claude-sandbox/instances`) and is mounted at
`/projects/<id>`. `$PWD` is **not** mounted in this mode — the clone is the project, so it does not
matter where you launched from. Add the current directory back with `-m .` if you want it.

The **instance id** is the handle. It is the directory name, the in-container path, and therefore
Claude's session key, so re-entering picks up where you left off:

```sh
claude-sandbox fix-42               # reattach; the tree is exactly as you left it
claude-sandbox fix-42 --resume      # ...including the conversation
claude-sandbox --pull fix-42        # fetch + fast-forward first
claude-sandbox --list-instances
claude-sandbox --rm-instance fix-42
```

Re-entering never touches your working tree. `--pull` is the only thing that does, and it is timid
on purpose: fast-forward or nothing. It refuses a dirty tree, a detached HEAD, an unfinished
rebase or merge, and a branch that has diverged — for any of those, fix it yourself in
`claude-sandbox --shell fix-42`.

**Cloning happens on the host**, with host git. It has to: your `~/.ssh/config` host aliases,
`known_hosts` and credential helpers live there and none of them exist inside the image. A useful
side effect is that `--net none` still gets you a fully populated tree to work on offline.

Positional arguments are only inspected *before* the first argument forwarded to Claude, so nothing
gets eaten:

```sh
claude-sandbox -p 'https://example.com/a/b is down'   # a prompt, not a clone
claude-sandbox --model opus                           # 'opus' is never an instance id
claude-sandbox 'explain this repo'                    # no such instance -> a prompt
```

A bare word is only treated as an instance id if that instance already exists. Use `-i ID` and
`--repo URL` when you want to be explicit.

## How `--resume` survives ephemeral containers

Claude Code keys session history off the absolute working directory: `~/.claude/projects/` contains
one directory per project, named by the path with `/` replaced by `-`. Because the launcher always
mounts the project at the same in-container path, every run of the same project resolves to the same
key — `/projects/myapp` → `~/.claude/projects/-projects-myapp/` — and that directory lives on the
host, so the next container sees the previous one's sessions.

Prompt history (up-arrow) is global, in `~/.claude/history.jsonl`, which is inside the same mount.

**The mount name is the project identity, not the host path.** Two different host directories with
the same basename share session history. Pass `-w othername` (or `-m dir:othername`) when you want
them kept apart.

A repo instance works the same way, with the instance id in place of the mount name:
`/projects/fix-42` → `~/.claude/projects/-projects-fix-42/`. Since the clone persists too, both
halves of a session — the tree and the conversation — survive the container.

## What's in the image

Debian trixie, plus:

- **Claude Code** — native binary, checksum-verified against the release manifest, at a pinnable
  version (`--build-arg CLAUDE_VERSION=2.1.267`; defaults to `stable`)
- **Node.js** 24.x LTS, npm
- **Python** 3.13 + venv/pip/pipx
- **Go** 1.27
- **Ruby** 3.3
- **C/C++** — gcc, g++, gdb, clang, clangd, lldb, cmake, ninja, pkg-config
- git, git-lfs, gh, openssh-client, ripgrep, fd, jq, curl/wget, and the usual shell tools

Auto-update is disabled (`DISABLE_AUTOUPDATER=1`). Since `~/.claude` is shared with the host, an
in-container update would churn your real config dir and re-download the binary on every run. The
image is the update unit — `claude-sandbox --build` pulls the current release.

## Host integration

- `~/.gitconfig` is mounted read-only.
- `$SSH_AUTH_SOCK` is **not** forwarded unless you pass `--git`, so by default the sandbox cannot
  reach a remote at all — see [No remote writes by default](#no-remote-writes-by-default).
- `~/.ssh/known_hosts` is mounted read-only, so `--git` pushes pass host-key verification.
  `~/.ssh/config` is deliberately *not* mounted — it names key files, agents and `ProxyJump` hosts
  that do not exist in the container (which is also why instances are cloned on the host). For a
  host you have never connected to, pass
  `-e GIT_SSH_COMMAND='ssh -o StrictHostKeyChecking=accept-new'`.
- `/etc/localtime` is mounted read-only so timestamps match the host.
- `TERM`, `COLORTERM`, and `TZ` are passed through.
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

## Caveats

- `~/.claude` is shared **read-write** with the host. Settings, plugins, skills, credentials, and
  history are all shared. The container is an isolation boundary for the *filesystem*, not for your
  Claude Code configuration — a sandboxed Claude can edit your global settings.
- **Instances are persistent state**, and the `--rm` promise above does not cover them: the clones
  outlive every container and are yours to manage with `--list-instances` / `--rm-instance` (or
  `rm -rf` on the directory). Two repos with the same basename need an explicit id — the launcher
  refuses to reuse an instance whose `origin` is a different repo rather than silently merging them.
- Only mounted directories are reachable. Everything else the container writes disappears on exit,
  including anything installed with `apt`, `npm -g`, `pip`, or `go install`. Add it to the Dockerfile
  if you need it to stick.
- The image is built for the uid:gid of whoever ran `--build`. On a machine with several users, each
  needs their own build (`--image claude-sandbox:alice`); the launcher warns when the ids don't match
  and keeps going — files stay correctly owned, the container user just has no name.
