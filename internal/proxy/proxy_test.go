package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TheFranconianCoder/portier/internal/supervisor"
)

type fakeApp struct {
	mu        sync.Mutex
	state     supervisor.State
	ready     chan struct{}
	dial      func(context.Context, string, string) (net.Conn, error)
	active    int
	starts    int
	lastError string
	stuck     bool
}

func newFakeApp(dial func(context.Context, string, string) (net.Conn, error), state supervisor.State) *fakeApp {
	ready := make(chan struct{})
	if state == supervisor.StateReady {
		close(ready)
	}
	return &fakeApp{state: state, ready: ready, dial: dial}
}

func (f *fakeApp) Status() supervisor.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return supervisor.Status{Name: "fake", Mode: "lazy", State: f.state, Transport: "unix", Active: f.active, LastError: f.lastError}
}

func (f *fakeApp) Start(string) {
	f.mu.Lock()
	if f.stuck || f.state == supervisor.StateReady || f.state == supervisor.StateStarting {
		f.mu.Unlock()
		return
	}
	f.state = supervisor.StateStarting
	f.starts++
	f.mu.Unlock()
	go func() {
		time.Sleep(10 * time.Millisecond)
		f.mu.Lock()
		f.state = supervisor.StateReady
		f.mu.Unlock()
		close(f.ready)
	}()
}

func (f *fakeApp) WaitReady(ctx context.Context) error {
	select {
	case <-f.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeApp) Stop(context.Context) error {
	f.mu.Lock()
	f.state = supervisor.StateStopped
	f.mu.Unlock()
	return nil
}

func (f *fakeApp) BeginRequest() {
	f.mu.Lock()
	f.active++
	f.mu.Unlock()
}

func (f *fakeApp) EndRequest() {
	f.mu.Lock()
	f.active--
	f.mu.Unlock()
}

func (f *fakeApp) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f.dial(ctx, network, addr)
}

func (f *fakeApp) startsCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

func upstream(t *testing.T) (string, func()) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "app.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello")
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		_, _ = fmt.Fprintf(w, "%d", n)
	})
	mux.HandleFunc("/sse", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		for i := 0; i < 3; i++ {
			_, _ = fmt.Fprintf(w, "data: %d\n\n", i)
			flusher.Flush()
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	return sock, func() {
		_ = srv.Close()
		_ = ln.Close()
	}
}

func dialUnix(sock string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}
}

func newProxy(t *testing.T, app *fakeApp) *httptest.Server {
	t.Helper()
	handler := New(app, "127.0.0.1:12345", slog.New(slog.NewTextHandler(io.Discard, nil)))
	return httptest.NewServer(handler)
}

func TestProxyDoesNotRestartStoppingApp(t *testing.T) {
	sock, closeUpstream := upstream(t)
	defer closeUpstream()
	app := newFakeApp(dialUnix(sock), supervisor.StateStopping)
	srv := newProxy(t, app)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if starts := app.startsCount(); starts != 0 {
		t.Fatalf("Start called %d times while stopping", starts)
	}
}

func TestProxyForwardsAndStreams(t *testing.T) {
	sock, closeUpstream := upstream(t)
	defer closeUpstream()
	app := newFakeApp(dialUnix(sock), supervisor.StateReady)
	srv := newProxy(t, app)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "hello" {
		t.Fatalf("hello: %d %q", resp.StatusCode, body)
	}

	payload := bytes.Repeat([]byte("x"), 1<<20)
	resp, err = http.Post(srv.URL+"/upload", "application/octet-stream", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "1048576" {
		t.Fatalf("upload = %q", body)
	}
}

func TestProxySSEFlushesFrames(t *testing.T) {
	sock, closeUpstream := upstream(t)
	defer closeUpstream()
	app := newFakeApp(dialUnix(sock), supervisor.StateReady)
	srv := newProxy(t, app)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/sse")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	reader := bufio.NewReader(resp.Body)
	frames := 0
	for frames < 3 {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE: %v after %d frames", err, frames)
		}
		if strings.HasPrefix(line, "data:") {
			frames++
		}
	}
	if frames != 3 {
		t.Fatalf("frames = %d", frames)
	}
}

func TestControlIsSameOriginOnly(t *testing.T) {
	sock, closeUpstream := upstream(t)
	defer closeUpstream()
	app := newFakeApp(dialUnix(sock), supervisor.StateReady)
	srv := newProxy(t, app)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/_portier/status", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var status supervisor.Status
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || status.State != supervisor.StateReady {
		t.Fatalf("status: %d %+v", resp.StatusCode, status)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/_portier/start", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site status = %d, want 403", resp.StatusCode)
	}
}

func TestLazyAppStartsOnRequest(t *testing.T) {
	sock, closeUpstream := upstream(t)
	defer closeUpstream()
	app := newFakeApp(dialUnix(sock), supervisor.StateStopped)
	srv := newProxy(t, app)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("stopped app status = %d, want 503", resp.StatusCode)
	}
	if app.startsCount() == 0 {
		t.Fatal("Start was not called")
	}

	// The second request arrives while the app becomes ready; a document
	// request waits for readiness and then proxies.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/hello", nil)
	req.Header.Set("Accept", "text/html")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "hello" {
		t.Fatalf("ready request = %d %q", resp.StatusCode, body)
	}
}

func TestProxyParallelRequests(t *testing.T) {
	sock, closeUpstream := upstream(t)
	defer closeUpstream()
	app := newFakeApp(dialUnix(sock), supervisor.StateReady)
	srv := newProxy(t, app)
	defer srv.Close()

	const n = 20
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(srv.URL + "/hello")
			if err != nil {
				errs <- err
				return
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(body) != "hello" {
				errs <- fmt.Errorf("status=%d body=%q", resp.StatusCode, body)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestFailedAppShowsTheError(t *testing.T) {
	app := newFakeApp(nil, supervisor.StateFailed)
	app.lastError = "not ready within 30s: health 403 Forbidden: invalid Host header"
	app.stuck = true
	srv := newProxy(t, app)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if !strings.Contains(string(body), "invalid Host header") {
		t.Fatalf("failure page does not show the error: %s", body)
	}
	if !strings.Contains(string(body), "portier logs NAME") {
		t.Fatalf("failure page does not show the next step: %s", body)
	}
}

func TestStartingAppPageRetries(t *testing.T) {
	app := newFakeApp(nil, supervisor.StateStarting)
	srv := newProxy(t, app)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "refresh") {
		t.Fatalf("starting page = %d %q", resp.StatusCode, body)
	}
}
