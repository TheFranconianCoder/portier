# Architecture

Portier is one Go binary with two roles: the CLI and the per-user daemon. The
daemon owns a set of **apps**, one TCP origin per app, and one supervisor per
app.

```text
browser (installed PWA)
   │  http://127.0.0.231:41001
   ▼
portier origin listener ── proxy ── Unix socket ── app process
   │
   └── /_portier/*  status, start, stop (same origin)

CLI ── Unix control socket (0600) ── daemon
```

## Components

| Package | Responsibility |
| --- | --- |
| `internal/app` | composition root: manifests, origins, supervisors, control server |
| `internal/registry` | binds the stable TCP origin, allocates a port from the range |
| `internal/supervisor` | process lifecycle, readiness, backoff, idle stop |
| `internal/proxy` | per-origin reverse proxy and `/_portier` control path |
| `internal/control` | CLI HTTP-over-Unix-socket server and client |
| `internal/manifest` | the app contract, validation, owner check, atomic write |
| `internal/transport` | probes AF_UNIX support; TCP is the fallback |
| `internal/config` | YAML config, XDG paths, loopback policy |
| `internal/platform` | systemd, launchd, Task Scheduler installers |
| `internal/openurl` | the plain OS URL handler used by `register` |

## Origin ownership

The PWA's identity is `scheme://host:port`. Portier allocates the port once,
writes it into the manifest and binds the listener before any request. The
listener stays open while the app is stopped, so the origin cannot be stolen.
The app itself never binds a TCP port; it listens on a Unix socket in the
private runtime directory.

This is why `/_portier/start` works without a browser dialog: the PWA is
already on portier's origin, so starting the app is a same-origin POST.

## Lifecycle

- `eager`: started at daemon start and restarted after a crash.
- `lazy`: started on the first request, restarted after a crash while desired,
  stopped after `idle_timeout` with zero active proxied requests. An SSE stream
  is one active request until the client disconnects.
- Start: spawn, wait for the socket (or the TCP ready file), poll the health
  path until `lifecycle` is not `starting`.
- Stop: `POST <quit>`, then `SIGTERM`, then kill after the timeout.
- Retire: replacing or unregistering an app closes its origin listener and
  server first, then permanently closes the supervisor. A retired supervisor
  never accepts a late start. Requests that arrive while an app is stopping do
  not revive it.
- Readiness failure: the app is marked `failed`, killed and retried with
  exponential backoff, at most five consecutive failures.

## Transport

`auto` prefers a Unix domain socket because it avoids an internal TCP port and
is owner-only. If `net.Listen("unix")` fails, portier starts the app with
`--addr 127.0.0.1:0 --ready-file <path>` and reads `PORTIER_ADDR=` from the
file. A tool never probes the transport itself; it only honours the flag it is
given.

## Proxy

`httputil.ReverseProxy` with a custom `DialContext`, `FlushInterval: -1` for
SSE, streaming request bodies and no proxy-level size limit. The `Host` header
stays the public origin; the readiness probe also sends it, so an app with a
same-origin guard accepts the health check. `/_portier/*` is intercepted before the proxy and is
never forwarded.

## Security

- Origins are loopback unless `allow_non_loopback` is set explicitly.
- Manifests must be regular files owned by the user and not group/world
  writable.
- The command is an absolute path, never a shell string.
- Runtime sockets live in a 0700 directory; the control socket is 0600. The
  control API is a Unix socket, not a TCP port.
- `/_portier/*` accepts only same-origin calls (`Sec-Fetch-Site`/`Origin`).
- No forward proxy and no CONNECT.

## Platform lifecycle

- Linux: systemd user unit; `Pdeathsig` ties the app to the daemon.
- macOS: LaunchAgent (`KeepAlive` on failure); no Dock icon.
- Windows: hidden logon task; job object with `KILL_ON_JOB_CLOSE`.
