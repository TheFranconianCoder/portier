# 0003 — Portier owns the origin and never launches the PWA

## Context

A PWA installed from `http://127.0.0.1:PORT` is bound to that origin. If the
port changes or another process takes it, the installation loses its storage
and its identity. A custom protocol handler could start the backend, but the
browser confirmation dialog makes it a poor cold-start experience. Launching
the installed PWA from the backend would add a second window identity and an
OS-specific launcher scan.

## Decision

Portier allocates the origin once, persists it in the manifest, binds the
listener at daemon start and keeps it open while the app runs or is stopped.
The PWA's control path is same-origin (`/_portier/start`), so starting an app
is an ordinary fetch with no dialog. Nothing launches the installed PWA: the
PWA icon is the entry point. `register` opens the plain setup URL once, through
the OS URL handler.

## Consequences

- The origin is stable across restarts and idle stops.
- Cold start is a same-origin request, not an OS protocol launch.
- The PWA remains the only visible icon; portier has no window and no tray.
- Changing the origin (IP or port) is a deliberate reinstall with new storage.
- Tools must use relative URLs and must not hardcode a host or port.
