// Package app is portier's composition root: it owns the manifest set, the
// origin listeners, the supervisors, the control server and the lifecycle.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/TheFranconianCoder/portier/internal/config"
	"github.com/TheFranconianCoder/portier/internal/control"
	"github.com/TheFranconianCoder/portier/internal/manifest"
	"github.com/TheFranconianCoder/portier/internal/proxy"
	"github.com/TheFranconianCoder/portier/internal/registry"
	"github.com/TheFranconianCoder/portier/internal/supervisor"
	"github.com/TheFranconianCoder/portier/internal/transport"
	"github.com/TheFranconianCoder/portier/internal/version"
)

type running struct {
	m      manifest.Manifest
	origin string
	ln     net.Listener
	srv    *http.Server
	sup    *supervisor.Supervisor
}

// Manager implements control.Backend.
type Manager struct {
	cfg    config.Config
	cfgPtr string
	log    *slog.Logger
	probe  transport.Capability

	regMu     sync.Mutex // serialises register/unregister
	mu        sync.Mutex // guards apps and loadErrors
	apps      map[string]*running
	errs      []string
	startedAt time.Time

	control *control.Server
}

// New builds a manager. Call Run to load manifests and serve.
func New(cfg config.Config, cfgPath string, log *slog.Logger) (*Manager, error) {
	if log == nil {
		log = slog.Default()
	}
	if err := config.EnsureDirs(); err != nil {
		return nil, err
	}
	rt, err := config.RuntimeDir()
	if err != nil {
		return nil, err
	}
	probe := transport.Probe(rt)
	if !probe.Unix {
		log.Info("unix sockets unavailable; falling back to TCP", "reason", probe.Reason)
	}
	return &Manager{
		cfg:       cfg,
		cfgPtr:    cfgPath,
		log:       log,
		probe:     probe,
		apps:      make(map[string]*running),
		startedAt: time.Now(),
	}, nil
}

// Run loads the manifests, starts eager apps, serves the control socket and
// blocks until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) error {
	socket, err := config.ControlSocket()
	if err != nil {
		return err
	}
	m.control = control.NewServer(socket, m, m.log)
	if err := m.control.Start(); err != nil {
		return err
	}
	defer func() { _ = m.control.Close() }()

	m.load()
	m.log.Info("portier ready", "version", version.String(), "transport", m.transportName(), "apps", len(m.List()))

	<-ctx.Done()
	m.shutdown()
	return nil
}

func (m *Manager) load() {
	dir, err := config.AppsDir()
	if err != nil {
		m.addErr(err)
		return
	}
	loaded, errs := manifest.LoadDir(dir, m.cfg)
	for _, err := range errs {
		m.addErr(err)
		m.log.Warn("manifest skipped", "err", err)
	}
	for _, entry := range loaded {
		item := entry.Manifest
		m.log.Info("loading app", "app", item.Name, "mode", item.Mode)
		if err := m.start(item, entry.Path); err != nil {
			m.addErr(fmt.Errorf("%s: %w", item.Name, err))
			m.log.Warn("app skipped", "app", item.Name, "err", err)
		}
	}
}

func (m *Manager) start(item manifest.Manifest, path string) error {
	host, port, err := item.HostPort()
	if err != nil {
		return err
	}
	ln, origin, err := registry.Allocate(m.cfg, host, port)
	if err != nil {
		return err
	}
	if port == 0 {
		item.Origin = origin
		if err := manifest.Write(path, item); err != nil {
			_ = ln.Close()
			return fmt.Errorf("persist origin: %w", err)
		}
	}
	if err := m.startApp(item, origin, ln); err != nil {
		_ = ln.Close()
		return err
	}
	return nil
}

func (m *Manager) startApp(item manifest.Manifest, origin string, ln net.Listener) error {
	transportName, err := m.transportFor(item)
	if err != nil {
		return err
	}
	rt, err := config.RuntimeDir()
	if err != nil {
		return err
	}
	logDir, err := config.LogDir()
	if err != nil {
		return err
	}
	runDir := filepath.Join(rt, "apps")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return err
	}
	sup := supervisor.New(supervisor.Options{
		Manifest:     item,
		Origin:       origin,
		Transport:    transportName,
		SocketPath:   filepath.Join(runDir, item.Name+".sock"),
		ReadyPath:    filepath.Join(runDir, item.Name+".ready"),
		LogPath:      filepath.Join(logDir, item.Name+".log"),
		StartTimeout: m.cfg.StartTimeout.D(),
		StopTimeout:  m.cfg.StopTimeout.D(),
		IdleTimeout:  m.cfg.IdleTimeout.D(),
		Log:          m.log,
	})
	handler := proxy.New(sup, origin, m.log)
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	r := &running{m: item, origin: origin, ln: ln, srv: srv, sup: sup}

	m.mu.Lock()
	if old := m.apps[item.Name]; old != nil {
		m.mu.Unlock()
		return fmt.Errorf("app %q is already registered", item.Name)
	}
	m.apps[item.Name] = r
	m.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			m.log.Warn("origin server stopped", "app", item.Name, "origin", origin, "err", err)
		}
	}()
	if item.Mode == manifest.ModeEager {
		sup.Start("eager")
	}
	m.log.Info("origin bound", "app", item.Name, "origin", origin, "transport", transportName)
	return nil
}

func (m *Manager) transportFor(item manifest.Manifest) (string, error) {
	switch item.Transport {
	case manifest.TransportUnix:
		if !m.probe.Unix {
			return "", fmt.Errorf("transport unix requested but unavailable: %s", m.probe.Reason)
		}
		return "unix", nil
	case manifest.TransportTCP:
		return "tcp", nil
	default:
		if m.probe.Unix {
			return "unix", nil
		}
		return "tcp", nil
	}
}

// Register implements control.Backend.
func (m *Manager) Register(req control.RegisterRequest) (control.AppStatus, error) {
	item := req.Manifest
	item.ApplyDefaults(m.cfg)
	if err := item.Validate(m.cfg); err != nil {
		return control.AppStatus{}, err
	}
	if !version.AtLeast(version.String(), item.MinPortier) {
		return control.AppStatus{}, fmt.Errorf("app %q requires portier %s, running %s", item.Name, item.MinPortier, version.String())
	}

	m.regMu.Lock()
	defer m.regMu.Unlock()

	// Stop and detach an existing registration before its origin is rebound.
	m.mu.Lock()
	old := m.apps[item.Name]
	if old != nil {
		delete(m.apps, item.Name)
	}
	m.mu.Unlock()

	host, port, err := item.HostPort()
	if err != nil {
		return control.AppStatus{}, err
	}
	// A repeated install must not move the PWA to a new origin. When the
	// incoming manifest leaves the port open, keep the origin this app already
	// had, whether it is still running or only on disk.
	if port == 0 {
		if previous := m.previousOrigin(item.Name, old); previous != "" {
			item.Origin = previous
			host, port, err = item.HostPort()
			if err != nil {
				return control.AppStatus{}, err
			}
		}
	}
	if old != nil {
		m.stopRunning(old)
	}
	ln, origin, err := registry.Allocate(m.cfg, host, port)
	if err != nil {
		return control.AppStatus{}, err
	}
	item.Origin = origin
	path := manifest.Path(mustAppsDir(), item.Name)
	if err := manifest.Write(path, item); err != nil {
		_ = ln.Close()
		return control.AppStatus{}, fmt.Errorf("write manifest: %w", err)
	}
	if err := m.startApp(item, origin, ln); err != nil {
		_ = ln.Close()
		return control.AppStatus{}, err
	}

	m.mu.Lock()
	r := m.apps[item.Name]
	m.mu.Unlock()
	if r == nil {
		return control.AppStatus{}, errors.New("registration disappeared")
	}
	r.sup.Start("register")
	ctx, cancel := context.WithTimeout(context.Background(), m.cfg.StartTimeout.D()+5*time.Second)
	defer cancel()
	_ = r.sup.WaitReady(ctx)
	return m.status(r), nil
}

// Unregister implements control.Backend.
func (m *Manager) Unregister(name string) error {
	m.regMu.Lock()
	defer m.regMu.Unlock()
	m.mu.Lock()
	r := m.apps[name]
	delete(m.apps, name)
	m.mu.Unlock()
	if r == nil {
		return fmt.Errorf("app %q is not registered", name)
	}
	m.stopRunning(r)
	_ = os.Remove(manifest.Path(mustAppsDir(), name))
	m.log.Info("unregistered", "app", name)
	return nil
}

func (m *Manager) previousOrigin(name string, old *running) string {
	if old != nil && old.origin != "" {
		return old.origin
	}
	path := manifest.Path(mustAppsDir(), name)
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var previous manifest.Manifest
	if err := yaml.Unmarshal(blob, &previous); err != nil {
		return ""
	}
	_, port, err := previous.HostPort()
	if err != nil || port == 0 {
		return ""
	}
	return previous.Origin
}

func (m *Manager) stopRunning(r *running) {
	// Stop accepting and serving requests before retiring the supervisor. While
	// the origin still served, a request could restart the app that is being
	// stopped and leave a supervisor that the manager no longer tracks.
	if r.srv != nil {
		_ = r.srv.Close()
	}
	if r.ln != nil {
		_ = r.ln.Close()
	}
	r.sup.Close()
}

// List implements control.Backend.
func (m *Manager) List() []control.AppStatus {
	m.mu.Lock()
	apps := make([]*running, 0, len(m.apps))
	for _, r := range m.apps {
		apps = append(apps, r)
	}
	m.mu.Unlock()
	out := make([]control.AppStatus, 0, len(apps))
	for _, r := range apps {
		out = append(out, m.status(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get implements control.Backend.
func (m *Manager) Get(name string) (control.AppStatus, bool) {
	m.mu.Lock()
	r := m.apps[name]
	m.mu.Unlock()
	if r == nil {
		return control.AppStatus{}, false
	}
	return m.status(r), true
}

// Start implements control.Backend.
func (m *Manager) Start(name string) error {
	r, err := m.lookup(name)
	if err != nil {
		return err
	}
	r.sup.Start("cli")
	return nil
}

// Stop implements control.Backend.
func (m *Manager) Stop(name string) error {
	r, err := m.lookup(name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.cfg.StopTimeout.D()+3*time.Second)
	defer cancel()
	return r.sup.Stop(ctx)
}

// Restart implements control.Backend.
func (m *Manager) Restart(name string) error {
	r, err := m.lookup(name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.cfg.StopTimeout.D()+5*time.Second)
	defer cancel()
	return r.sup.Restart(ctx)
}

func (m *Manager) lookup(name string) (*running, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.apps[name]
	if r == nil {
		return nil, fmt.Errorf("app %q is not registered", name)
	}
	return r, nil
}

// Doctor implements control.Backend.
func (m *Manager) Doctor() control.DoctorReport {
	exe, _ := os.Executable()
	checks := []control.Check{
		{Name: "unix_socket", OK: m.probe.Unix, Detail: m.probe.Reason},
		{Name: "transport", OK: true, Detail: m.transportName()},
	}
	if apps, err := config.AppsDir(); err != nil {
		checks = append(checks, control.Check{Name: "apps_dir", OK: false, Detail: err.Error()})
	} else if info, err := os.Stat(apps); err != nil {
		checks = append(checks, control.Check{Name: "apps_dir", OK: false, Detail: err.Error()})
	} else if !info.IsDir() {
		checks = append(checks, control.Check{Name: "apps_dir", OK: false, Detail: apps + " is not a directory"})
	} else {
		checks = append(checks, control.Check{Name: "apps_dir", OK: true, Detail: apps})
	}
	if logs, err := config.LogDir(); err != nil {
		checks = append(checks, control.Check{Name: "log_dir", OK: false, Detail: err.Error()})
	} else if err := os.MkdirAll(logs, 0o700); err != nil {
		checks = append(checks, control.Check{Name: "log_dir", OK: false, Detail: err.Error()})
	} else if f, err := os.CreateTemp(logs, ".doctor-*"); err != nil {
		checks = append(checks, control.Check{Name: "log_dir", OK: false, Detail: "not writable: " + err.Error()})
	} else {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		checks = append(checks, control.Check{Name: "log_dir", OK: true, Detail: logs})
	}
	m.mu.Lock()
	runningApps := make([]*running, 0, len(m.apps))
	for _, r := range m.apps {
		runningApps = append(runningApps, r)
	}
	m.mu.Unlock()
	sort.Slice(runningApps, func(i, j int) bool { return runningApps[i].m.Name < runningApps[j].m.Name })
	for _, r := range runningApps {
		app := m.status(r)
		ok := app.State == "ready" || app.State == "starting" || app.State == "stopped"
		detail := fmt.Sprintf("%s %s (%s)", app.State, app.Transport, app.Origin)
		if app.LastError != "" {
			detail += ": " + app.LastError
		}
		checks = append(checks, control.Check{Name: "app/" + app.Name, OK: ok, Detail: detail})
		if r.m.Mise != nil {
			checks = append(checks, m.miseCheck(r.m))
		} else if isVersionedMisePath(r.m.Command) {
			checks = append(checks, control.Check{
				Name:   "runner/" + app.Name,
				OK:     false,
				Detail: "versioned mise path; use a mise runner so updates follow",
			})
		}
	}
	m.mu.Lock()
	errs := append([]string{}, m.errs...)
	m.mu.Unlock()
	for _, err := range errs {
		checks = append(checks, control.Check{Name: "load", OK: false, Detail: err})
	}
	return control.DoctorReport{Version: version.String(), Transport: m.transportName(), Executable: exe, StartedAt: m.startedAt, Checks: checks}
}

// Version implements control.Backend.
func (m *Manager) Version() string { return version.String() }

func (m *Manager) status(r *running) control.AppStatus {
	st := r.sup.Status()
	runner := "direct"
	miseTool, miseDir := "", ""
	if r.m.Mise != nil {
		runner = "mise"
		miseTool = r.m.Mise.Tool
		miseDir = r.m.Mise.Dir
	}
	return control.AppStatus{
		Name:       st.Name,
		Origin:     r.origin,
		Mode:       st.Mode,
		State:      string(st.State),
		Transport:  st.Transport,
		Runner:     runner,
		MiseTool:   miseTool,
		MiseDir:    miseDir,
		PID:        st.PID,
		Restarts:   st.Restarts,
		Active:     st.Active,
		StartedAt:  st.StartedAt,
		LastError:  st.LastError,
		AppVersion: st.AppVersion,
		LogPath:    st.LogPath,
	}
}

func (m *Manager) miseCheck(item manifest.Manifest) control.Check {
	mise := item.Mise
	bin := mise.Bin
	if bin == "" {
		found, err := exec.LookPath("mise")
		if err != nil {
			return control.Check{Name: "mise/" + item.Name, OK: false, Detail: "mise not found"}
		}
		bin = found
	}
	dir := mise.Dir
	if dir == "" {
		dir = item.Cwd
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	args := make([]string, 0, 4)
	if dir != "" {
		args = append(args, "-C", dir)
	}
	args = append(args, "which", mise.Tool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = os.Environ()
	for key, value := range mise.Env() {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	out, err := cmd.CombinedOutput()
	detail := strings.TrimSpace(string(out))
	if err != nil {
		if detail == "" {
			detail = err.Error()
		}
		return control.Check{Name: "mise/" + item.Name, OK: false, Detail: detail}
	}
	return control.Check{Name: "mise/" + item.Name, OK: true, Detail: mise.Tool + " -> " + detail}
}

func isVersionedMisePath(path string) bool {
	slashed := filepath.ToSlash(path)
	return strings.Contains(slashed, "/mise/installs/") || strings.Contains(slashed, "/.local/share/mise/installs/")
}

func (m *Manager) transportName() string {
	if m.probe.Unix {
		return "unix"
	}
	return "tcp"
}

func (m *Manager) addErr(err error) {
	m.mu.Lock()
	m.errs = append(m.errs, err.Error())
	m.mu.Unlock()
}

func (m *Manager) shutdown() {
	m.mu.Lock()
	apps := make([]*running, 0, len(m.apps))
	for _, r := range m.apps {
		apps = append(apps, r)
	}
	m.apps = make(map[string]*running)
	m.mu.Unlock()
	for _, r := range apps {
		m.stopRunning(r)
	}
}

func mustAppsDir() string {
	dir, err := config.AppsDir()
	if err != nil {
		return "."
	}
	return dir
}
