// Package control is the private CLI channel over a Unix socket. It is not a
// network API: the socket is 0600 in a 0700 runtime directory.
package control

import (
	"time"

	"github.com/TheFranconianCoder/portier/internal/manifest"
)

// AppStatus is the stable shape the CLI and the PWA control path render.
type AppStatus struct {
	Name       string    `json:"name"`
	Origin     string    `json:"origin"`
	Mode       string    `json:"mode"`
	State      string    `json:"state"`
	Transport  string    `json:"transport"`
	Runner     string    `json:"runner,omitempty"`
	MiseTool   string    `json:"mise_tool,omitempty"`
	MiseDir    string    `json:"mise_dir,omitempty"`
	PID        int       `json:"pid"`
	Restarts   int       `json:"restarts"`
	Active     int       `json:"active"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	AppVersion string    `json:"app_version,omitempty"`
	LogPath    string    `json:"log_path,omitempty"`
}

// RegisterRequest carries a manifest to the daemon. The daemon owns the file
// under its apps directory and the allocated origin in its state file.
type RegisterRequest struct {
	Manifest manifest.Manifest `json:"manifest"`
}

// RegisterResponse returns the registered app, including the final origin.
type RegisterResponse struct {
	App AppStatus `json:"app"`
}

// Check is one doctor result.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// DoctorReport is the daemon's self-diagnosis.
type DoctorReport struct {
	Version    string    `json:"version"`
	Transport  string    `json:"transport"`
	Executable string    `json:"executable,omitempty"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	Checks     []Check   `json:"checks"`
}

// ErrorResponse is the body of every non-2xx control response.
type ErrorResponse struct {
	Error string `json:"error"`
}

// Backend is implemented by the app manager.
type Backend interface {
	List() []AppStatus
	Get(name string) (AppStatus, bool)
	Register(req RegisterRequest) (AppStatus, error)
	Unregister(name string) error
	Start(name string) error
	Stop(name string) error
	Restart(name string) error
	Doctor() DoctorReport
	Version() string
}
