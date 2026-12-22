// Package proxy is the per-origin HTTP server: it answers the app's own
// control path, starts a lazy app on demand, and forwards everything else over
// the app's Unix socket (or its TCP fallback).
package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"

	"github.com/TheFranconianCoder/portier/internal/supervisor"
)

// App is the slice of a supervised process the proxy needs.
type App interface {
	Status() supervisor.Status
	Start(reason string)
	WaitReady(ctx context.Context) error
	Stop(ctx context.Context) error
	BeginRequest()
	EndRequest()
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// Handler serves one origin.
type Handler struct {
	app    App
	origin string
	log    *slog.Logger
	proxy  *httputil.ReverseProxy
}

// New builds the handler for one app.
func New(app App, origin string, log *slog.Logger) *Handler {
	if log == nil {
		log = slog.Default()
	}
	transport := &http.Transport{
		DialContext:         app.DialContext,
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   false,
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "portier"
			// The app must see the public origin, not the fake upstream name.
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
		},
		Transport:     transport,
		FlushInterval: -1, // SSE: never buffer a frame
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			st := app.Status()
			log.Warn("proxy error", "origin", origin, "path", r.URL.Path, "state", st.State, "err", err)
			w.Header().Set("X-Portier-State", string(st.State))
			if st.State == supervisor.StateStarting {
				w.Header().Set("Retry-After", "1")
			}
			http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		},
	}
	return &Handler{app: app, origin: origin, log: log, proxy: rp}
}

// ServeHTTP implements the origin's handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/_portier/") {
		h.serveControl(w, r)
		return
	}

	st := h.app.Status()
	if st.State != supervisor.StateReady {
		// A request starts a stopped app, but it must not undo a stop that is
		// already in progress. In particular, replacing a registration closes
		// the old supervisor while its origin is still draining; reviving it
		// there leaves an untracked process behind.
		if st.State != supervisor.StateStopping {
			h.app.Start("request")
		}
		if st.State == supervisor.StateStopping {
			h.unavailable(w, r)
			return
		}
		if wantsDocument(r) {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			err := h.app.WaitReady(ctx)
			cancel()
			if err != nil {
				h.unavailable(w, r)
				return
			}
		} else {
			h.unavailable(w, r)
			return
		}
	}

	h.app.BeginRequest()
	defer h.app.EndRequest()
	h.proxy.ServeHTTP(w, r)
}

func wantsDocument(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Dest") == "document" {
		return true
	}
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}

func (h *Handler) unavailable(w http.ResponseWriter, r *http.Request) {
	st := h.app.Status()
	w.Header().Set("X-Portier-State", string(st.State))
	w.Header().Set("Retry-After", "1")
	if !wantsDocument(r) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"state": st.State, "error": st.LastError})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	if st.State == supervisor.StateFailed {
		_, _ = fmt.Fprintf(w, failedPage, html.EscapeString(h.origin), html.EscapeString(st.LastError))
		return
	}
	_, _ = io.WriteString(w, startingPage)
}

// failedPage is what the browser shows when the app cannot start. Without it a
// failed app looked like an endless "Starting…" page, because the retry loop
// hid the real error.
const failedPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>App cannot start</title>
<style>body{font:16px system-ui;padding:2rem;max-width:42rem;color:#111}code{background:#f1f1f1;padding:.15rem .35rem;border-radius:4px}pre{background:#f7f7f7;padding:1rem;white-space:pre-wrap;word-break:break-word}</style>
</head><body>
<h1>App failed to start</h1>
<p><code>%s</code> is registered, but its process did not become ready.</p>
<pre>%s</pre>
<p>Run <code>portier status NAME</code> and <code>portier logs NAME</code> in a terminal for the full output, then <code>portier restart-app NAME</code>.</p>
<p><a href="/">Retry</a></p>
</body></html>`

const startingPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Starting</title>
<meta http-equiv="refresh" content="1">
</head><body style="font:16px system-ui;padding:2rem">Starting the app…</body></html>`

func (h *Handler) serveControl(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r, h.origin) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/_portier/health":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case r.Method == http.MethodGet && r.URL.Path == "/_portier/status":
		writeJSON(w, http.StatusOK, h.app.Status())
	case r.Method == http.MethodPost && r.URL.Path == "/_portier/start":
		h.app.Start("control")
		writeJSON(w, http.StatusAccepted, map[string]any{"state": h.app.Status().State})
	case r.Method == http.MethodPost && r.URL.Path == "/_portier/stop":
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = h.app.Stop(ctx)
		}()
		writeJSON(w, http.StatusAccepted, map[string]any{"state": supervisor.StateStopping})
	default:
		http.NotFound(w, r)
	}
}

// sameOrigin rejects cross-site control calls. Requests without either header
// (curl, older clients) are accepted because the control path is loopback-only.
func sameOrigin(r *http.Request, origin string) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if got := r.Header.Get("Origin"); got != "" && got != "http://"+origin {
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
