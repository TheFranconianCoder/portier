<h1 align="center">Portier</h1>

<p align="center"><em>A local desktop agent for Go apps with a browser UI.</em></p>

<p align="center">
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white" alt="Go 1.27"></a>
  <a href="https://github.com/TheFranconianCoder/portier/releases"><img src="https://img.shields.io/github/v/release/TheFranconianCoder/portier?include_prereleases&amp;label=release" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MPL--2.0-blue" alt="MPL-2.0"></a>
  <a href="#platform-notes"><img src="https://img.shields.io/badge/platform-Linux%20%2B%20macOS%20%2B%20Windows-0078D6?logo=windows&logoColor=white" alt="Linux, macOS and Windows"></a>
  <a href="#platform-notes"><img src="https://img.shields.io/badge/desktop-loopback%20default-2ea44f" alt="Desktop, loopback default"></a>
</p>

Portier is a local desktop agent for Go apps with a browser UI. It owns one
stable loopback origin per app, starts the app on demand, and proxies HTTP over
a Unix domain socket. The installed PWA is the only visible app icon; portier
itself has no window, no tray and no PWA.

**Status:** the v1 daemon, CLI, Unix-socket proxy, lazy/eager lifecycle, idle
stop and per-user installers for Linux, macOS and Windows are implemented.
Release binaries are published as GitHub releases.

## Why

A PWA installed from `http://127.0.0.1:PORT` is bound to that exact origin. If
the port is free while the app is down, another process can take it and break
the installation. Portier solves three problems at once:

- **A stable origin.** Portier binds `127.0.0.231:<port>` and holds it for the
  lifetime of the registration. The app binds no TCP port at all.
- **A start without a browser dialog.** The PWA's control path
  (`/_portier/start`) is same-origin, so opening the app is an ordinary fetch,
  not a custom protocol handler.
- **One lifecycle.** `lazy` apps start on the first request and stop after an
  idle timeout; `eager` apps start at login. Both are supervised and restarted
  after a crash.

The app still runs in a real browser, so `getDisplayMedia`, File System Access,
Wake Lock and every other browser API remain available. Portier is the native
part: an installer, a supervisor and a proxy.

## Install a release

Download the binary for your platform from the latest GitHub release, check it
against `SHA256SUMS`, and put it on a stable path:

```bash
chmod +x portier-linux-amd64
mv portier-linux-amd64 ~/.local/bin/portier
portier install
```

The same binary is installable from source with Go:

```bash
go install github.com/TheFranconianCoder/portier/cmd/portier@latest
portier install
```

`install` points the login agent at the binary you ran. Use a stable path, or
run `portier install` again after moving it.

## Quick start from source

```bash
mise install
task build

./dist/portier install        # per-user login agent, no icon
./dist/portier top            # live table, Ctrl-C to quit
```

A mise-managed app uses the runner instead of a binary path:

```bash
portier register --name roughcast --mise --mise-tool roughcast --arg serve --open
```

A tool registers itself during its own `install`:

```bash
portier register \
  --name roughcast \
  --command "$HOME/.local/bin/roughcast" \
  --arg serve \
  --mode lazy \
  --open
```

`register` allocates an origin from `40000-49999`, starts the app once, waits
for readiness, writes the manifest and opens the plain URL in the default
browser. The PWA is installed from that origin by the user. Portier never
launches the installed PWA; the PWA icon is the entry point after that.

## Commands

```text
portier serve                 run the daemon in the foreground
portier install               install the per-user login agent
portier uninstall             remove it
portier restart               restart the installed agent
portier list [--json]         registered apps
portier status [name]         daemon or one app
portier register ...          register and start an app once
portier unregister NAME       stop and remove a registration
portier start NAME            start an app
portier stop NAME             stop an app
portier restart-app NAME      restart an app
portier logs NAME [-f]        app log
portier top                   live table
portier doctor                daemon, manifests, sockets, service
portier version               build identity
```

## Documentation

- [`docs/contract.md`](docs/contract.md) — what an app must provide.
- [`ARCHITECTURE.md`](ARCHITECTURE.md) — components and data flow.
- [`docs/operations.md`](docs/operations.md) — install, update, logs, ports.
- [`docs/adr/`](docs/adr/) — the decisions behind the design.

## Platform notes

Portier is a **desktop** agent. The default address is `127.0.0.231`, because
the whole `127.0.0.0/8` range is loopback and a browser secure context. A
non-loopback install is an explicit opt-in (`allow_non_loopback: true`) and the
operator is responsible for exposure.

- **Linux:** systemd user unit, `RuntimeDirectory=portier`, `Pdeathsig` kills an
  app if the daemon crashes.
- **macOS:** LaunchAgent with `KeepAlive` on failure; no Dock icon.
- **Windows:** hidden per-user logon task, job object with
  `KILL_ON_JOB_CLOSE`.

## License

MPL-2.0. See [`LICENSE`](LICENSE).
