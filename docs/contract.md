# The portier contract

A tool that wants to be started and proxied by portier provides three things:

1. a **manifest**,
2. a **process mode** that listens on `--socket` or `--addr`,
3. a small **HTTP contract** for readiness and shutdown.

There is no schema generator. This file and `internal/manifest` are the source
of truth; change both together.

## Manifest

`$XDG_CONFIG_HOME/portier/apps/<name>.yaml` (portier writes it during
`register`):

```yaml
contract: 1
name: roughcast
# Either a direct binary:
command: /home/me/.local/bin/roughcast
# ... or a mise runner (mutually exclusive with command):
# mise:
#   tool: roughcast          # executable name; may differ from name (alias)
#   dir: /home/me/Code/roughcast   # optional; global config + $HOME otherwise
#   bin: /home/me/.local/bin/mise  # optional; resolved at registration
args: [serve]
cwd: /home/me
origin: 127.0.0.231:41001   # omitted or :0 allocates from the range
mode: lazy                  # lazy | eager
transport: auto             # auto | unix | tcp
health: /api/v1/status
quit: /api/v1/quit
open_path: /
min_portier: 0.1.0
env:
  SOME_KEY: value
```

- `name` matches `^[a-z0-9][a-z0-9-]{0,62}$` and names the file.
- `command` is absolute, exists and is executable. `command` and `mise` are
  mutually exclusive.
- `origin` is an IP and port. A non-loopback host requires
  `allow_non_loopback: true` in the portier config.
- `mode: lazy` starts on the first request and stops after the idle timeout.
  `mode: eager` starts at login and stays up.
- `transport: auto` prefers the Unix socket and falls back to TCP.
- `open_path` is opened as a plain URL after `register`; portier never launches
  the installed PWA.
- `min_portier` is a dotted numeric floor. `dev` builds are always accepted.

## Process

The tool is started by portier with exactly one of:

```text
tool serve --socket /run/user/1000/portier/apps/<name>.sock
tool serve --addr 127.0.0.1:0 --ready-file /run/user/1000/portier/apps/<name>.ready
```

The second form is the TCP fallback. The tool must write the actual address to
the ready file as one line:

```text
PORTIER_ADDR=127.0.0.1:54321
```

Rules:

- Do not fork or daemonize. Portier supervises the process.
- Log to stdout/stderr. Portier captures both into
  `$XDG_STATE_HOME/portier/logs/<name>.log`.
- Exit 0 for a clean shutdown, non-zero for a failure.
- Do not bind another TCP port. The origin belongs to portier.
- Use relative URLs only. `window.location.origin` is the public origin; there
  is no hardcoded host or port.
- Treat `Host` as the public origin. If the app validates it (a same-origin
  guard), accept the registered origin, including Portier's loopback address;
  do not hardcode `127.0.0.1` or a port. Portier also sends the public origin as
  `Host` on its own readiness probe.

Environment:

| Variable | Meaning |
| --- | --- |
| `PORTIER_APP` | manifest name |
| `PORTIER_ORIGIN` | public origin, e.g. `127.0.0.231:41001` |
| `PORTIER_TRANSPORT` | `unix` or `tcp` |
| `PORTIER_VERSION` | portier build |

`PORTIER_ORIGIN` is for logging and absolute links in external output. The
frontend must not bake it into assets.

## HTTP

### `GET /api/v1/status`

Available as soon as the listener is up, even while the app is still opening
its data. Return `200` and JSON:

```json
{"version": "1.4.0", "lifecycle": "ready"}
```

`lifecycle` is `starting`, `ready`, `degraded` or `stopping`. Portier treats a
200 with `starting` as "not ready yet" and keeps polling. The path is
configurable per manifest; the default is shown above.

### `POST /api/v1/quit`

Optional but recommended. Return `202`, stop accepting new work and exit
within five seconds. Portier falls back to `SIGTERM` and then a hard kill.

### `/_portier/*`

Reserved for portier. The tool must not handle these paths; the proxy
intercepts them:

| Method | Path | Meaning |
| --- | --- | --- |
| GET | `/_portier/health` | portier is alive |
| GET | `/_portier/status` | app state without starting it |
| POST | `/_portier/start` | start the app |
| POST | `/_portier/stop` | stop the app |

The PWA may call these same-origin. Its service worker must treat
`/_portier/*` as network-only and must serve the cached shell when the proxy
answers `503` with `X-Portier-State: starting`.

## Service worker

- Cache the app shell, never `/_portier/*` and never the data API.
- A `503` while the app starts is a state, not an error: serve the cached shell
  and show the boot state.
- The installed PWA is the entry point. Do not add a button that calls the
  operating system's URL handler or a custom protocol.

## Runner: mise

A mise-managed app uses the `mise` block instead of `command`:

```yaml
name: thought-keeper
args: [serve]
mise:
  tool: tk                       # the executable mise runs; may be an alias
  dir: /home/me/Code/thought-keeper  # optional
  bin: /home/me/.local/bin/mise      # optional; otherwise LookPath
  data_dir: /home/me/.local/share/mise       # optional
  config_dir: /home/me/.config/mise          # optional
  global_config: /home/me/.config/mise/config.toml  # optional
  auto_install: false
```

Portier starts:

```text
mise -C <dir> exec -- <tool> <args…> --socket …
```

- `tool` is independent of `name`; use `--mise-tool` for an alias.
- `dir` is optional. Without it, mise uses the global config and the app cwd
  (or `$HOME`). Set it for a project-scoped `.mise.toml`.
- `auto_install` is off by default (`MISE_NOT_FOUND_AUTO_INSTALL=0`); a login
  agent never reaches the network to repair itself.
- Portier does not store the resolved version path. After `mise upgrade`, the
  next start uses the new version; for a running eager app run
  `portier restart-app <name>` (or the app's own restart command).
- A direct `command` under `.../mise/installs/...` is a versioned path; Portier
  warns during `register` and `doctor`. Prefer the mise runner.

CLI:

```bash
portier register --name roughcast --mise --mise-tool roughcast --arg serve --open
```

`--mise-dir`, `--mise-bin`, `--mise-data-dir`, `--mise-config-dir`,
`--mise-global-config` and `--mise-auto-install` are optional.

## Install

The tool's own install command should:

1. ensure portier is installed and compatible (`portier version`, compare with
   `min_portier`),
2. call `portier register --name ... --command ... --mode ...`,
3. let portier open the plain setup URL; print nothing that asks the user to
   open a port by hand.

`portier register` accepts `--open=false` for CI and scripts. It exits non-zero
when the app registers but does not become ready, so an installer can report
the failure.

## Example

```bash
portier register \
  --name roughcast \
  --command "$HOME/.local/bin/roughcast" \
  --arg serve \
  --mode lazy \
  --transport auto \
  --open
```

The daemon writes `~/.config/portier/apps/roughcast.yaml` with the allocated
origin and starts the app once. The browser opens the plain URL. The user
installs the PWA from there; later launches use the PWA icon, which portier
starts on demand.
