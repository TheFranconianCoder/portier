// Package supervisor owns one app process: start, readiness, restart, stop and
// the idle timer that lets a lazy app disappear again.
package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TheFranconianCoder/portier/internal/manifest"
	"github.com/TheFranconianCoder/portier/internal/version"
)

// State is the process state the proxy and the CLI report.
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateReady    State = "ready"
	StateStopping State = "stopping"
	StateFailed   State = "failed"
)

const maxConsecutiveFailures = 5

// Options describe one supervised app.
type Options struct {
	Manifest     manifest.Manifest
	Origin       string
	Transport    string // "unix" or "tcp"
	SocketPath   string
	ReadyPath    string
	LogPath      string
	StartTimeout time.Duration
	StopTimeout  time.Duration
	IdleTimeout  time.Duration
	Log          *slog.Logger
}

// Status is a point-in-time snapshot for the control API and the PWA.
type Status struct {
	Name       string    `json:"name"`
	Origin     string    `json:"origin"`
	Mode       string    `json:"mode"`
	State      State     `json:"state"`
	Transport  string    `json:"transport"`
	PID        int       `json:"pid"`
	Restarts   int       `json:"restarts"`
	Active     int       `json:"active"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	AppVersion string    `json:"app_version,omitempty"`
	SocketPath string    `json:"-"`
	LogPath    string    `json:"-"`
}

// Supervisor is safe for concurrent use.
type Supervisor struct {
	opts Options
	log  *slog.Logger

	opMu       sync.Mutex // serialises Stop, Close and Restart
	mu         sync.Mutex
	state      State
	desired    bool
	closed     bool
	cmd        *exec.Cmd
	pid        int
	startedAt  time.Time
	lastErr    string
	appVersion string
	restarts   int
	failures   int
	active     int
	tcpAddr    string
	done       chan struct{}
	idleTimer  *time.Timer
	generation int
}

// New builds a stopped supervisor.
func New(opts Options) *Supervisor {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	return &Supervisor{opts: opts, log: log, state: StateStopped}
}

// Start asks for the process to run. It is idempotent and never blocks on the
// process becoming ready.
func (s *Supervisor) Start(reason string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.desired = true
	s.generation++
	if s.state == StateStarting || s.state == StateReady {
		s.mu.Unlock()
		return
	}
	if s.state == StateStopping {
		// The stop loop resumes a desired app when it finishes.
		s.mu.Unlock()
		return
	}
	s.state = StateStarting
	s.lastErr = ""
	s.appVersion = ""
	s.mu.Unlock()
	go s.launch(reason)
}

func (s *Supervisor) launch(reason string) {
	s.mu.Lock()
	if s.closed || s.state != StateStarting {
		s.mu.Unlock()
		return
	}
	opts := s.opts
	s.mu.Unlock()

	for _, p := range []string{opts.SocketPath, opts.ReadyPath, opts.LogPath} {
		if p != "" {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				s.fail(fmt.Errorf("create runtime directory: %w", err))
				return
			}
		}
	}
	if opts.Transport == "unix" {
		_ = os.Remove(opts.SocketPath)
	}
	_ = os.Remove(opts.ReadyPath)

	logFile, err := openLog(opts.LogPath)
	if err != nil {
		s.fail(fmt.Errorf("open log: %w", err))
		return
	}

	launch, err := opts.Manifest.Launch(opts.Transport, opts.SocketPath, opts.ReadyPath)
	if err != nil {
		_ = logFile.Close()
		s.fail(err)
		return
	}

	cmd := exec.CommandContext(context.Background(), launch.Path, launch.Args...)
	cmd.Dir = launch.Dir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = appEnv(opts.Manifest, opts.Origin, opts.Transport, launch.Env)
	configureProcess(cmd)

	s.log.Info("starting app", "app", opts.Manifest.Name, "reason", reason, "transport", opts.Transport)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		s.fail(fmt.Errorf("start: %w", err))
		return
	}
	assignToJob(cmd.Process.Pid)

	done := make(chan struct{})
	s.mu.Lock()
	s.cmd = cmd
	s.pid = cmd.Process.Pid
	s.startedAt = time.Now()
	s.done = done
	s.mu.Unlock()

	go s.wait(cmd, logFile, done)
	go s.waitReady(done)
}

func (s *Supervisor) wait(cmd *exec.Cmd, logFile *os.File, done chan struct{}) {
	err := cmd.Wait()
	_ = logFile.Close()
	close(done)

	s.mu.Lock()
	if s.cmd != cmd {
		s.mu.Unlock()
		return
	}
	expected := s.closed || s.state == StateStopping || !s.desired
	s.cmd = nil
	s.pid = 0
	s.tcpAddr = ""
	if expected {
		s.state = StateStopped
		s.mu.Unlock()
		return
	}
	s.state = StateFailed
	s.failures++
	s.restarts++
	if err != nil {
		s.lastErr = "exited: " + err.Error()
	} else {
		s.lastErr = "exited"
	}
	s.log.Warn("app exited unexpectedly", "app", s.opts.Manifest.Name, "err", err, "failures", s.failures)
	retry := !s.closed && s.desired && s.failures <= maxConsecutiveFailures
	backoff := backoff(s.failures)
	s.mu.Unlock()

	if retry {
		time.AfterFunc(backoff, func() {
			s.mu.Lock()
			ok := !s.closed && s.desired && s.state == StateFailed
			s.mu.Unlock()
			if ok {
				s.Start("restart")
			}
		})
	}
}

func (s *Supervisor) waitReady(done chan struct{}) {
	deadline := time.Now().Add(s.opts.StartTimeout)
	lastDetail := "no health response yet"
	client := &http.Client{
		Timeout: 1500 * time.Millisecond,
		Transport: &http.Transport{
			DialContext:       s.DialContext,
			DisableKeepAlives: true,
		},
	}
	defer client.CloseIdleConnections()

	for {
		select {
		case <-done:
			return
		default:
		}
		s.mu.Lock()
		state := s.state
		s.mu.Unlock()
		if state != StateStarting {
			return
		}
		if time.Now().After(deadline) {
			s.fail(fmt.Errorf("not ready within %s: %s", s.opts.StartTimeout, lastDetail))
			return
		}
		addr, ok := s.upstreamAddr()
		if !ok {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+s.opts.Manifest.Health, nil)
		var resp *http.Response
		var err error
		if reqErr == nil {
			// The app sees the public origin, just as it does through the
			// proxy. Apps with a Host/same-origin guard (Tachograph) reject the
			// internal "portier" pseudo-host.
			req.Host = s.opts.Origin
			resp, err = client.Do(req)
		} else {
			err = reqErr
		}
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && !lifecycleStarting(body) {
				s.mu.Lock()
				if s.closed || s.state != StateStarting {
					s.mu.Unlock()
					return
				}
				s.state = StateReady
				s.failures = 0
				s.appVersion = jsonString(body, "version")
				s.mu.Unlock()
				s.log.Info("app ready", "app", s.opts.Manifest.Name)
				return
			}
			if resp.StatusCode != http.StatusOK {
				detail := strings.TrimSpace(string(body))
				if len(detail) > 512 {
					detail = detail[:512] + "…"
				}
				lastDetail = fmt.Sprintf("health %s: %s", resp.Status, detail)
			} else {
				lastDetail = "health is starting"
			}
		} else {
			lastDetail = err.Error()
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (s *Supervisor) upstreamAddr() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts.Transport == "unix" {
		return "portier", true
	}
	if s.tcpAddr == "" {
		if addr := readReadyFile(s.opts.ReadyPath); addr != "" {
			s.tcpAddr = addr
		}
	}
	if s.tcpAddr == "" {
		return "", false
	}
	return s.tcpAddr, true
}

// WaitReady blocks until the app is ready, failed, or ctx expires.
func (s *Supervisor) WaitReady(ctx context.Context) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		st := s.Status()
		switch st.State {
		case StateReady:
			return nil
		case StateFailed:
			if st.LastError == "" {
				return errors.New("app failed to start")
			}
			return errors.New(st.LastError)
		case StateStopped:
			if !s.isDesired() {
				return errors.New("app is stopped")
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Stop asks the app to quit, then terminates it. A clean stop is sticky: a
// crash restarts, a deliberate stop does not.
func (s *Supervisor) Stop(ctx context.Context) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.stop(ctx)
}

func (s *Supervisor) stop(ctx context.Context) error {
	s.mu.Lock()
	s.desired = false
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	if s.state == StateStopped {
		s.mu.Unlock()
		return nil
	}
	if s.state == StateFailed && s.cmd == nil {
		s.state = StateStopped
		s.mu.Unlock()
		return nil
	}
	s.state = StateStopping
	cmd := s.cmd
	done := s.done
	s.mu.Unlock()

	if cmd != nil {
		quitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = s.Quit(quitCtx)
		cancel()
	}

	wait := s.opts.StopTimeout
	if cmd == nil {
		wait = 0
	}
	if done != nil && wait > 0 {
		select {
		case <-done:
		case <-time.After(wait):
		}
	}

	s.mu.Lock()
	still := s.cmd != nil
	pid := s.pid
	s.mu.Unlock()
	if still && pid > 0 {
		terminateProcess(pid)
		select {
		case <-doneOrNil(done):
		case <-time.After(2 * time.Second):
			killProcess(pid)
		}
	}

	s.mu.Lock()
	s.cmd = nil
	s.pid = 0
	s.tcpAddr = ""
	s.state = StateStopped
	resume := s.desired && !s.closed
	s.mu.Unlock()
	s.log.Info("app stopped", "app", s.opts.Manifest.Name)
	if resume {
		s.Start("resume")
	}
	return nil
}

// Restart stops and starts the app.
func (s *Supervisor) Restart(ctx context.Context) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := s.stop(ctx); err != nil {
		return err
	}
	s.Start("restart")
	return nil
}

// Quit posts the app's quit path over the current transport.
func (s *Supervisor) Quit(ctx context.Context) error {
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DialContext:       s.DialContext,
			DisableKeepAlives: true,
		},
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://portier"+s.opts.Manifest.Quit, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// Status returns a snapshot.
func (s *Supervisor) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{
		Name:       s.opts.Manifest.Name,
		Origin:     s.opts.Origin,
		Mode:       s.opts.Manifest.Mode,
		State:      s.state,
		Transport:  s.opts.Transport,
		PID:        s.pid,
		Restarts:   s.restarts,
		Active:     s.active,
		StartedAt:  s.startedAt,
		LastError:  s.lastErr,
		AppVersion: s.appVersion,
		SocketPath: s.opts.SocketPath,
		LogPath:    s.opts.LogPath,
	}
}

// BeginRequest marks one proxied request as active. An SSE response keeps it
// active until the client goes away.
func (s *Supervisor) BeginRequest() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active++
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

// EndRequest marks one proxied request as finished and arms the idle timer for
// a lazy app.
func (s *Supervisor) EndRequest() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active > 0 {
		s.active--
	}
	if s.active != 0 || s.opts.Manifest.Mode != manifest.ModeLazy || s.opts.IdleTimeout <= 0 {
		return
	}
	if s.state != StateReady || !s.desired {
		return
	}
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	generation := s.generation
	s.idleTimer = time.AfterFunc(s.opts.IdleTimeout, func() { s.idleStop(generation) })
}

func (s *Supervisor) idleStop(generation int) {
	s.mu.Lock()
	// A Start or Restart after the timer was armed invalidates the stop. Without
	// this, a restart racing the idle timer could start the app twice.
	if s.closed || generation != s.generation || s.active != 0 || s.state != StateReady || !s.desired || s.opts.Manifest.Mode != manifest.ModeLazy {
		s.mu.Unlock()
		return
	}
	s.desired = false
	s.mu.Unlock()
	s.log.Info("idle stop", "app", s.opts.Manifest.Name)
	ctx, cancel := context.WithTimeout(context.Background(), s.opts.StopTimeout+2*time.Second)
	defer cancel()
	_ = s.Stop(ctx)
}

// DialContext dials the app's Unix socket or internal TCP address.
func (s *Supervisor) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	if s.opts.Transport == "unix" {
		return d.DialContext(ctx, "unix", s.opts.SocketPath)
	}
	s.mu.Lock()
	tcp := s.tcpAddr
	s.mu.Unlock()
	if tcp == "" {
		return nil, errors.New("app has no TCP address yet")
	}
	return d.DialContext(ctx, "tcp", tcp)
}

// Close retires the supervisor permanently and stops its process. Unlike Stop,
// a concurrent Start can never revive it: the manager drops its reference to a
// replaced or unregistered app, so a restarted process would leak.
func (s *Supervisor) Close() {
	s.mu.Lock()
	s.closed = true
	s.desired = false
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	s.mu.Unlock()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), s.opts.StopTimeout+2*time.Second)
	defer cancel()
	_ = s.stop(ctx)
}

func (s *Supervisor) fail(err error) {
	s.mu.Lock()
	s.state = StateFailed
	s.lastErr = err.Error()
	s.failures++
	retry := !s.closed && s.desired && s.failures <= maxConsecutiveFailures
	backoff := backoff(s.failures)
	pid := s.pid
	s.mu.Unlock()
	s.log.Warn("app failed", "app", s.opts.Manifest.Name, "err", err)
	if pid > 0 {
		terminateProcess(pid)
	}
	if retry {
		time.AfterFunc(backoff, func() {
			s.mu.Lock()
			ok := !s.closed && s.desired && s.state == StateFailed
			s.mu.Unlock()
			if ok {
				s.Start("retry")
			}
		})
	}
}

func (s *Supervisor) isDesired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.desired
}

func appEnv(m manifest.Manifest, origin, transport string, extra map[string]string) []string {
	env := make(map[string]string, len(os.Environ())+len(m.Env)+len(extra)+4)
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok {
			env[key] = value
		}
	}
	for key, value := range m.Env {
		env[key] = value
	}
	for key, value := range extra {
		env[key] = value
	}
	env["PORTIER_APP"] = m.Name
	env["PORTIER_ORIGIN"] = origin
	env["PORTIER_TRANSPORT"] = transport
	env["PORTIER_VERSION"] = version.String()
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

func openLog(path string) (*os.File, error) {
	if path == "" {
		return os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	}
	// Keep a single previous generation. A log that grew past 10 MB while the
	// app was stopped is rotated before the next start; the current log remains
	// the one `portier logs` reads.
	if info, err := os.Stat(path); err == nil && info.Size() > 10<<20 {
		rotated := path + ".1"
		_ = os.Remove(rotated)
		_ = os.Rename(path, rotated)
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

func readReadyFile(path string) string {
	if path == "" {
		return ""
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(blob), "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "PORTIER_ADDR="); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func lifecycleStarting(body []byte) bool {
	return jsonString(body, "lifecycle") == "starting"
}

func jsonString(body []byte, key string) string {
	// The status payload is small and the daemon only needs two scalar fields;
	// a full decoder would add no value here.
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	if value, ok := payload[key].(string); ok {
		return value
	}
	return ""
}

func doneOrNil(done chan struct{}) <-chan struct{} {
	if done == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return done
}

func backoff(failures int) time.Duration {
	if failures < 1 {
		failures = 1
	}
	d := time.Second << min(failures-1, 5)
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}
