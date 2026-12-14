# Operations

## Install a release

Download the matching binary and `SHA256SUMS` from the latest GitHub release,
verify the checksum, and put the binary on a stable path before installing the
login agent:

```bash
chmod +x portier-linux-amd64
mv portier-linux-amd64 ~/.local/bin/portier
portier install
```

Or install the latest tagged build with Go:

```bash
go install github.com/TheFranconianCoder/portier/cmd/portier@latest
portier install
```

## Build from source

```bash
mise install
task build
./dist/portier install
```

`install` writes a per-user login agent and starts it. It points at the binary
you ran, so use a stable path (`mise`, `~/.local/bin`) or re-run `install` after
moving it. There is no tray icon, no Dock icon and no Start Menu shortcut for
portier itself.

- **Linux:** `~/.config/systemd/user/portier.service`; `systemctl --user
  status portier`.
- **macOS:** `~/Library/LaunchAgents/dev.franconian.portier.plist`;
  `launchctl print gui/$(id -u)/dev.franconian.portier`.
- **Windows:** a hidden task named `Portier`; `schtasks /Query /TN Portier`.

The default config is written to `$XDG_CONFIG_HOME/portier/config.yaml` (on
macOS `~/Library/Application Support/portier/config.yaml`, on Windows
`%APPDATA%\portier\config.yaml`) if it does not exist. It is complete; edit
only what you need.

## Register an app

```bash
portier register \
  --name thought-keeper \
  --command "$HOME/.local/bin/thought-keeper" \
  --arg serve \
  --mode eager \
  --open
```

- `--mode lazy` starts on the first request and stops after `idle_timeout`.
- `--mode eager` starts with portier and stays up.
- `--port` fixes the origin port. `--port 0` (default) allocates from
  `port_min`–`port_max`.
- `--ip` overrides `default_ip`.
- `--open=false` suppresses the browser opening (CI, remote shells).

The daemon writes the manifest with the final origin and starts the app once.
If the app does not become ready within `start_timeout`, `register` exits
non-zero and `portier logs <name>` shows why.

## Register a mise-managed app

```bash
mise use -g roughcast@latest
portier register --name roughcast --mise --mise-tool roughcast --arg serve --open
```

With a project pin:

```bash
portier register --name roughcast --mise --mise-tool roughcast \
  --mise-dir "$PWD" --arg serve --open
```

`--mise-tool` is the executable name and may differ from `--name` (an alias).
`--mise-dir` is optional; without it mise uses the global config and `$HOME`.
After `mise upgrade`, a `lazy` app picks the new version on its next start; for
`eager`, run `portier restart-app <name>`. No re-registration is needed.

Portier itself is installed from a concrete binary path. With mise, run
`portier install` after `mise upgrade portier` so the service points at the new
version; `install` warns when the path is versioned. The mise runner is for the
apps, not for the agent.

## Update portier

Portier is a normal binary. Update it through the channel you installed it
from, then reinstall the login agent:

```bash
go install github.com/TheFranconianCoder/portier/cmd/portier@latest
portier install     # rewrites the service path if it moved
portier restart
```

With mise, the same install is
`mise use -g go:github.com/TheFranconianCoder/portier/cmd/portier@latest`.

`portier doctor` compares the running daemon with the CLI binary: it reports a
different executable path, and it reports a binary whose modification time is
newer than the daemon's start time. Both mean the service still runs the old
build; `portier restart` picks the new one up. The check matters because
development builds all use the version `dev`, so the version comparison alone
cannot tell them apart. The service points at the current executable path, so a
version manager that changes the path needs `portier install` again. On Windows
the running executable is locked; stop the task first (the `install` command
does the right thing).

## Logs and diagnosis

```bash
portier list
portier status roughcast
portier logs roughcast -n 100
portier logs roughcast -f
portier doctor
portier top
```

The daemon log is `$XDG_STATE_HOME/portier/daemon.log` (macOS
`~/Library/Logs/portier/daemon.log`, Windows `%LOCALAPPDATA%\portier`).
Per-app logs are in the `logs/` subdirectory. A log over 10 MB is moved to
`<name>.log.1` before the next start; there is one previous generation.

`doctor` checks the transport probe, the apps directory, the log directory,
each app's state, the daemon's executable and the installed service. A start
timeout names the last health response, so a rejected Host (`403`) or a wrong
path is visible in `portier status`/`logs` instead of a bare "not ready". A
browser request to a failed app shows that error instead of an endless
"Starting…" page, with the origin and the next commands. `top` uses the alternate screen and redraws in place; when
stdout is not a terminal it prints one snapshot and exits.

## Ports and addresses

- Default origin IP: `127.0.0.231`. The whole `127.0.0.0/8` range is loopback
  and a browser secure context; the dedicated address avoids collisions with
  services on `127.0.0.1`.
- Default range: `40000`–`49999`.
- The origin is allocated once and persisted in the manifest. Changing it is a
  new PWA installation with new storage.
- The app's internal transport is a Unix socket in
  `$XDG_RUNTIME_DIR/portier/apps/` (0700). If AF_UNIX is unavailable, portier
  uses a dynamic internal TCP port and a ready file.

## Server installs

Portier is a desktop agent. On a server it only makes sense as an explicit
decision:

```yaml
default_ip: 192.0.2.10
allow_non_loopback: true
```

You are responsible for the firewall and for the fact that every proxied app
becomes reachable without authentication. A system-wide unit is not generated;
run `portier serve` under your own supervisor and pass `--config`.

## Uninstall

```bash
portier uninstall
```

This removes the login agent. Registered manifests remain under the user's
config directory so a reinstall can pick up where it left off. Remove them with
`portier unregister <name>` or delete `apps/` manually. An installed PWA is not
removed by portier; uninstall it from the browser if the origin is gone.

## Troubleshooting

- **`portier is not running`** — `portier install`, or run `portier serve` in a
  terminal.
- **`origin ... is in use`** — another process holds the port. `portier doctor`
  names the app. A new origin is a new PWA, so edit the manifest's `origin` and
  register again only when you accept a fresh install.
- **`app failed`** — `portier logs <name>`; the last error is also in
  `portier status <name>`.
- **PWA shows "Starting" forever** — only a starting app auto-refreshes. A
  failed app answers with the real error and the origin; `portier status` and
  `portier logs` have the rest. If the daemon was rebuilt, run
  `portier restart` first: a stale daemon can probe with the wrong `Host` and
  never see the app become ready.
- **Windows task does not start** — `schtasks /Query /TN Portier /V /FO LIST`;
  the task is per-user and needs an interactive logon.
