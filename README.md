# claude-sandbox

Run Claude Code inside a throwaway Docker container, without it feeling like one.

- The current directory is mounted at `/projects/<name>` and becomes the working directory.
- The container runs as **your** uid:gid, so files Claude writes stay owned by you — no root-squashed
  permissions to clean up afterwards.
- Containers are `--rm` and store nothing. All state lives in the host's `~/.claude` and
  `~/.claude.json`, which are bind-mounted in — so `claude-sandbox --resume` works across containers,
  and you never have to log in again inside one.
- Extra directories can be mounted alongside the project with `-m`.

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

Anything the launcher does not recognise is forwarded verbatim to `claude`, so every Claude Code
flag works. Use `--` to stop launcher parsing explicitly.

### Options

| Flag | Meaning |
|---|---|
| `-m, --mount DIR[:NAME]` | Also mount `DIR` at `/projects/NAME` (default `NAME` = basename). Repeatable. Each extra mount is passed to Claude as `--add-dir`. |
| `-w, --workdir NAME` | Name for the `$PWD` mount (default: basename of `$PWD`). |
| `--yolo` | Add `--dangerously-skip-permissions`. |
| `--shell` | Start `bash -l` instead of `claude`. |
| `-e, --env VAR[=VALUE]` | Pass an environment variable through. Repeatable. |
| `--net MODE` | Docker network mode (default `bridge`; `none` for an offline container). |
| `--image TAG` | Image to use (default `claude-sandbox:latest`). |
| `--build` | (Re)build the image first — this is how you update Claude Code. |
| `--no-run` | With `--build`: build only. |
| `--docker-arg ARG` | Extra raw `docker run` argument. Repeatable. |

Also read from the environment: `CLAUDE_SANDBOX_IMAGE`, `CLAUDE_SANDBOX_NET`,
`CLAUDE_SANDBOX_CONFIG_DIR`, `CLAUDE_SANDBOX_CONFIG_JSON`.

### Mounting extra directories

```sh
claude-sandbox -m ~/Documents/code/shared-lib -m ~/notes:docs
```

gives you `/projects/shared-lib` and `/projects/docs` next to the project, both already added to
Claude's allowed directories. Two mounts that would land on the same name are rejected rather than
silently merged — disambiguate with `:NAME`.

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
- `$SSH_AUTH_SOCK` is forwarded, so `git push` over SSH works without copying keys in.
- `/etc/localtime` is mounted read-only so timestamps match the host.
- `TERM`, `COLORTERM`, and `TZ` are passed through.
- **Git identity** is resolved on the host for the current directory and forwarded as
  `GIT_AUTHOR_*` / `GIT_COMMITTER_*`. This matters if your identity comes from an
  `includeIf "gitdir:~/..."` block: that condition can never match inside the container, where repos
  live under `/projects`. Resolution needs `$PWD` to be a repo; if it isn't, no identity is
  forwarded — set one with `-e GIT_AUTHOR_NAME=... -e GIT_AUTHOR_EMAIL=...`.

## Caveats

- `~/.claude` is shared **read-write** with the host. Settings, plugins, skills, credentials, and
  history are all shared. The container is an isolation boundary for the *filesystem*, not for your
  Claude Code configuration — a sandboxed Claude can edit your global settings.
- Only mounted directories are reachable. Everything else the container writes disappears on exit,
  including anything installed with `apt`, `npm -g`, `pip`, or `go install`. Add it to the Dockerfile
  if you need it to stick.
- The image is built for the uid:gid of whoever ran `--build`. On a machine with several users, each
  needs their own build (`--image claude-sandbox:alice`); the launcher warns when the ids don't match
  and keeps going — files stay correctly owned, the container user just has no name.
