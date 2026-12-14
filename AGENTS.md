# Working agreements

This project follows the global rules in `~/.agents/AGENTS.md`. The rules below
are specific to portier.

## Product boundary

- **Portier is infrastructure.** It has no PWA, no window, no tray and no TUI.
  `portier top` is a plain ANSI table, not a TUI framework.
- **Nothing launches an installed PWA.** Portier and its tools open a plain URL
  through the operating system's URL handler, and only during install/register.
  The PWA icon is the entry point afterwards.
- **Portier owns the origin.** The app binds a Unix socket; portier binds the
  TCP origin and proxies. Do not reintroduce an app-owned origin.
- **Desktop first.** The defaults are loopback. `allow_non_loopback` is an
  explicit operator decision.

## Code

- Go 1.27, `CGO_ENABLED=0`, static binaries.
- The CLI uses Cobra; do not replace it with `flag`.
- Standard library first. The only runtime dependencies are Cobra, `yaml.v3`
  and `golang.org/x/sys`.
- `httputil.ReverseProxy` is the proxy. Do not hand-roll HTTP framing.
- Every process gets a process group on Unix, `Pdeathsig` on Linux, and a job
  object on Windows.
- Tables and fakes in tests; no test framework.

## Contract

- A manifest is a declaration under `$XDG_CONFIG_HOME/portier/apps/<name>.yaml`.
  The binary version of the contract lives in `internal/manifest`.
- `docs/contract.md` is the human-readable source of truth for tools. Change
  both together.
- The control path `/_portier/*` is reserved for portier and is never proxied.

## Verification

```bash
gofmt -l .
go vet ./...
go test ./...
golangci-lint run
```

Every new behavior needs a test. A proxy change needs an SSE or large-body
case; a process change needs a start/stop/readiness case.

## Git hooks

- `task hooks` installs the lefthook hooks (`.opencode` is not involved).
- pre-commit runs `task audit` when `go.mod`/`go.sum` change, formats Go files
  and runs the linter.
- pre-push runs `task check` (format, vet, tests, lint).
- The first commit in a fresh repository must use `LEFTHOOK=0`: lefthook cannot
  stash unstaged changes before HEAD exists. Run `task hooks` afterwards.
