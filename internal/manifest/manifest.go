// Package manifest defines the one contract an app declares to portier. The
// file is a declaration, not state: portier keeps allocated origins in its own
// state directory so a rewrite never loses the user's comments.
package manifest

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/TheFranconianCoder/portier/internal/config"
)

// Contract is the manifest schema version this binary understands.
const Contract = 1

var (
	nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	toolRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

// Mode is how portier treats the app at daemon start.
const (
	ModeLazy  = "lazy"
	ModeEager = "eager"
)

// Transport is how portier reaches the app.
const (
	TransportAuto = "auto"
	TransportUnix = "unix"
	TransportTCP  = "tcp"
)

// Mise runs an app through `mise exec`. Tool is the executable name passed to
// mise, which may differ from the portier name (an alias). Dir is the config
// and project directory; when empty, the global config and the app cwd (or
// home) apply.
type Mise struct {
	Tool         string `yaml:"tool"`
	Dir          string `yaml:"dir,omitempty"`
	Bin          string `yaml:"bin,omitempty"`
	DataDir      string `yaml:"data_dir,omitempty"`
	ConfigDir    string `yaml:"config_dir,omitempty"`
	GlobalConfig string `yaml:"global_config,omitempty"`
	AutoInstall  bool   `yaml:"auto_install,omitempty"`
}

// Manifest describes one app.
type Manifest struct {
	Contract   int               `yaml:"contract"`
	Name       string            `yaml:"name"`
	Command    string            `yaml:"command,omitempty"`
	Mise       *Mise             `yaml:"mise,omitempty"`
	Args       []string          `yaml:"args"`
	Cwd        string            `yaml:"cwd"`
	Origin     string            `yaml:"origin"`
	Mode       string            `yaml:"mode"`
	Transport  string            `yaml:"transport"`
	Health     string            `yaml:"health"`
	Quit       string            `yaml:"quit"`
	OpenPath   string            `yaml:"open_path"`
	MinPortier string            `yaml:"min_portier"`
	Env        map[string]string `yaml:"env"`
}

// ApplyDefaults fills the optional fields and normalises the origin.
func (m *Manifest) ApplyDefaults(cfg config.Config) {
	if m.Contract == 0 {
		m.Contract = Contract
	}
	if strings.TrimSpace(m.Mode) == "" {
		m.Mode = ModeLazy
	}
	if strings.TrimSpace(m.Transport) == "" {
		m.Transport = TransportAuto
	}
	if strings.TrimSpace(m.Health) == "" {
		m.Health = "/api/v1/status"
	}
	if strings.TrimSpace(m.Quit) == "" {
		m.Quit = "/api/v1/quit"
	}
	if strings.TrimSpace(m.OpenPath) == "" {
		m.OpenPath = "/"
	}
	if m.Mise != nil {
		if strings.TrimSpace(m.Mise.Tool) == "" {
			m.Mise.Tool = m.Name
		}
		m.Mise.Tool = strings.TrimSpace(m.Mise.Tool)
		m.Mise.Dir = strings.TrimSpace(m.Mise.Dir)
		m.Mise.Bin = strings.TrimSpace(m.Mise.Bin)
		m.Mise.DataDir = strings.TrimSpace(m.Mise.DataDir)
		m.Mise.ConfigDir = strings.TrimSpace(m.Mise.ConfigDir)
		m.Mise.GlobalConfig = strings.TrimSpace(m.Mise.GlobalConfig)
	}
	origin := strings.TrimSpace(m.Origin)
	if origin == "" {
		origin = cfg.DefaultIP + ":0"
	}
	if !strings.Contains(origin, ":") {
		origin += ":0"
	}
	if host, port, err := net.SplitHostPort(origin); err == nil && strings.TrimSpace(host) == "" {
		origin = net.JoinHostPort(cfg.DefaultIP, port)
	}
	m.Origin = origin
	m.Mode = strings.ToLower(strings.TrimSpace(m.Mode))
	m.Transport = strings.ToLower(strings.TrimSpace(m.Transport))
}

// Validate rejects manifests that are unsafe or unusable.
func (m Manifest) Validate(cfg config.Config) error {
	if m.Contract != Contract {
		return fmt.Errorf("contract %d is not supported (want %d)", m.Contract, Contract)
	}
	if !nameRE.MatchString(m.Name) {
		return fmt.Errorf("name %q must match %s", m.Name, nameRE)
	}
	if m.Mise != nil {
		if strings.TrimSpace(m.Command) != "" {
			return errors.New("command and mise are mutually exclusive")
		}
		if err := m.Mise.validate(); err != nil {
			return err
		}
	} else {
		if strings.TrimSpace(m.Command) == "" {
			return errors.New("manifest needs command or mise")
		}
		if !filepath.IsAbs(m.Command) {
			return fmt.Errorf("command %q must be an absolute path", m.Command)
		}
		info, err := os.Stat(m.Command)
		if err != nil {
			return fmt.Errorf("command %q: %w", m.Command, err)
		}
		if info.IsDir() {
			return fmt.Errorf("command %q is a directory", m.Command)
		}
		if !isExecutable(info) {
			return fmt.Errorf("command %q is not executable", m.Command)
		}
	}
	if strings.TrimSpace(m.Cwd) != "" {
		if !filepath.IsAbs(m.Cwd) {
			return fmt.Errorf("cwd %q must be an absolute path", m.Cwd)
		}
		cwdInfo, err := os.Stat(m.Cwd)
		if err != nil {
			return fmt.Errorf("cwd %q: %w", m.Cwd, err)
		}
		if !cwdInfo.IsDir() {
			return fmt.Errorf("cwd %q is not a directory", m.Cwd)
		}
	}
	if err := validateOrigin(m.Origin, cfg); err != nil {
		return err
	}
	switch m.Mode {
	case ModeLazy, ModeEager:
	default:
		return fmt.Errorf("mode %q must be %q or %q", m.Mode, ModeLazy, ModeEager)
	}
	switch m.Transport {
	case TransportAuto, TransportUnix, TransportTCP:
	default:
		return fmt.Errorf("transport %q must be %q, %q or %q", m.Transport, TransportAuto, TransportUnix, TransportTCP)
	}
	for name, value := range map[string]string{"health": m.Health, "quit": m.Quit, "open_path": m.OpenPath} {
		if !strings.HasPrefix(value, "/") {
			return fmt.Errorf("%s %q must start with /", name, value)
		}
	}
	for key, value := range m.Env {
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "=\x00") {
			return fmt.Errorf("env key %q is invalid", key)
		}
		if strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("env value for %q contains NUL", key)
		}
	}
	return nil
}

func (m Mise) validate() error {
	if !toolRE.MatchString(m.Tool) {
		return fmt.Errorf("mise.tool %q must match %s", m.Tool, toolRE)
	}
	if m.Dir != "" {
		if !filepath.IsAbs(m.Dir) {
			return fmt.Errorf("mise.dir %q must be an absolute path", m.Dir)
		}
		info, err := os.Stat(m.Dir)
		if err != nil {
			return fmt.Errorf("mise.dir %q: %w", m.Dir, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("mise.dir %q is not a directory", m.Dir)
		}
	}
	if m.Bin != "" {
		if !filepath.IsAbs(m.Bin) {
			return fmt.Errorf("mise.bin %q must be an absolute path", m.Bin)
		}
		info, err := os.Stat(m.Bin)
		if err != nil {
			return fmt.Errorf("mise.bin %q: %w", m.Bin, err)
		}
		if info.IsDir() {
			return fmt.Errorf("mise.bin %q is a directory", m.Bin)
		}
		if !isExecutable(info) {
			return fmt.Errorf("mise.bin %q is not executable", m.Bin)
		}
	}
	for name, path := range map[string]string{
		"mise.data_dir":      m.DataDir,
		"mise.config_dir":    m.ConfigDir,
		"mise.global_config": m.GlobalConfig,
	} {
		if path != "" && !filepath.IsAbs(path) {
			return fmt.Errorf("%s %q must be an absolute path", name, path)
		}
	}
	return nil
}

func validateOrigin(origin string, cfg config.Config) error {
	host, portText, err := net.SplitHostPort(origin)
	if err != nil {
		return fmt.Errorf("origin %q: %w", origin, err)
	}
	if strings.TrimSpace(host) == "" {
		host = cfg.DefaultIP
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("origin %q has an invalid port", origin)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return fmt.Errorf("origin host %q is not a concrete address", host)
		}
		if !ip.IsLoopback() && !cfg.AllowNonLoopback {
			return fmt.Errorf("origin host %q is not loopback: set allow_non_loopback true to accept exposure", host)
		}
		return nil
	}
	// A hostname can only be intended for a non-loopback install. Binding it is
	// the user's responsibility, exactly as the configuration says.
	if !cfg.AllowNonLoopback {
		return fmt.Errorf("origin host %q is not a loopback IP", host)
	}
	return nil
}

// HostPort splits the origin into its bindable host and port.
func (m Manifest) HostPort() (string, int, error) {
	host, portText, err := net.SplitHostPort(m.Origin)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return "", 0, err
	}
	return host, port, nil
}

// URL returns the plain HTTP URL the app is reachable at. The install flow
// opens this URL; portier never tries to launch the installed PWA.
func (m Manifest) URL(origin string) string {
	path := m.OpenPath
	if path == "" {
		path = "/"
	}
	return "http://" + origin + path
}

// Launch is the exact process portier starts for an app.
type Launch struct {
	Path string
	Args []string
	Env  map[string]string
	Dir  string
}

// Launch builds the process. A mise runner resolves the tool at each start;
// the version path is never stored in the manifest.
func (m Manifest) Launch(transport, socketPath, readyPath string) (Launch, error) {
	appArgs := append([]string{}, m.Args...)
	switch transport {
	case TransportAuto, TransportUnix:
		appArgs = append(appArgs, "--socket", socketPath)
	case TransportTCP:
		appArgs = append(appArgs, "--addr", "127.0.0.1:0", "--ready-file", readyPath)
	default:
		return Launch{}, fmt.Errorf("unknown transport %q", transport)
	}
	if m.Mise == nil {
		return Launch{Path: m.Command, Args: appArgs, Dir: m.Cwd}, nil
	}
	bin := m.Mise.Bin
	if bin == "" {
		found, err := exec.LookPath("mise")
		if err != nil {
			return Launch{}, fmt.Errorf("find mise: %w", err)
		}
		bin = found
	}
	miseArgs := make([]string, 0, 6+len(appArgs))
	if m.Mise.Dir != "" {
		miseArgs = append(miseArgs, "-C", m.Mise.Dir)
	}
	miseArgs = append(miseArgs, "exec", "--", m.Mise.Tool)
	miseArgs = append(miseArgs, appArgs...)
	dir := m.Mise.Dir
	if dir == "" {
		dir = m.Cwd
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	return Launch{Path: bin, Args: miseArgs, Env: m.Mise.Env(), Dir: dir}, nil
}

// Env returns the MISE_* environment for the child. Auto-install is off by
// default: a login agent must not reach the network to repair itself.
func (m Mise) Env() map[string]string {
	env := map[string]string{}
	if m.DataDir != "" {
		env["MISE_DATA_DIR"] = m.DataDir
	}
	if m.ConfigDir != "" {
		env["MISE_CONFIG_DIR"] = m.ConfigDir
	}
	if m.GlobalConfig != "" {
		env["MISE_GLOBAL_CONFIG_FILE"] = m.GlobalConfig
	}
	if !m.AutoInstall {
		env["MISE_NOT_FOUND_AUTO_INSTALL"] = "0"
	}
	return env
}

// Load reads and validates one manifest.
func Load(path string, cfg config.Config) (Manifest, error) {
	if err := CheckOwner(path); err != nil {
		return Manifest{}, err
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := yaml.Unmarshal(blob, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse %s: %w", path, err)
	}
	m.ApplyDefaults(cfg)
	if err := m.Validate(cfg); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// Loaded is a manifest and the file it came from.
type Loaded struct {
	Path     string
	Manifest Manifest
}

// LoadDir reads every *.yaml and *.yml manifest in dir. Invalid files are
// returned as errors while the valid ones remain usable.
func LoadDir(dir string, cfg config.Config) ([]Loaded, []error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []error{err}
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var out []Loaded
	var errs []error
	for _, name := range names {
		path := filepath.Join(dir, name)
		m, err := Load(path, cfg)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		stem := strings.TrimSuffix(strings.TrimSuffix(name, ".yaml"), ".yml")
		if stem != m.Name {
			errs = append(errs, fmt.Errorf("%s: file must be named %s.yaml after app %q", path, m.Name, m.Name))
			continue
		}
		out = append(out, Loaded{Path: path, Manifest: m})
	}
	return out, errs
}

// Write stores a manifest atomically with owner-only permissions.
func Write(path string, m Manifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	blob, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".portier-manifest-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(blob); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// Path returns the manifest path for an app name.
func Path(dir, name string) string {
	return filepath.Join(dir, name+".yaml")
}

// ErrNotFound is returned when a manifest name has no file.
var ErrNotFound = errors.New("manifest not found")
