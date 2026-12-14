# 0002 — A Unix socket between portier and the app

## Context

The app must not bind a TCP port: the origin belongs to portier and must stay
stable for the installed PWA. An internal TCP port would create a second port
namespace, another conflict surface and another exposed listener.

## Decision

Portier binds the TCP origin and proxies HTTP to the app over a Unix domain
socket in a 0700 runtime directory. The app accepts `--socket PATH`. If AF_UNIX
is unavailable, portier starts the app with `--addr 127.0.0.1:0` and a ready
file containing the actual address, then proxies over TCP.

## Consequences

- Exactly one TCP listener per app, owned by portier. The origin cannot be
  stolen while the app is down.
- The app's socket is owner-only and never appears on the network.
- SSE, chunked bodies, large uploads, parallel connections and WebSocket
  upgrades all work: a Unix socket is a full-duplex byte stream.
- `REMOTE_ADDR` is not meaningful; portier sets `X-Forwarded-For`. Loopback
  traffic does not need more.
- Socket paths have platform length limits; portier keeps them short.
- The TCP fallback costs one extra contract flag (`--ready-file`) and is
  decided by portier, not by the app.
