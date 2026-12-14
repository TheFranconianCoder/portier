package manifest

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/TheFranconianCoder/portier/internal/config"
)

func testExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func validManifest(t *testing.T) Manifest {
	t.Helper()
	m := Manifest{
		Contract:  Contract,
		Name:      "alpha",
		Command:   testExe(t),
		Args:      []string{"serve"},
		Origin:    "127.0.0.231:0",
		Mode:      ModeLazy,
		Transport: TransportAuto,
	}
	m.ApplyDefaults(config.Default())
	return m
}

func TestApplyDefaults(t *testing.T) {
	cfg := config.Default()
	m := Manifest{Name: "alpha", Command: testExe(t)}
	m.ApplyDefaults(cfg)
	if m.Contract != Contract || m.Mode != ModeLazy || m.Transport != TransportAuto {
		t.Fatalf("defaults = %+v", m)
	}
	if m.Health != "/api/v1/status" || m.Quit != "/api/v1/quit" || m.OpenPath != "/" {
		t.Fatalf("paths = %q %q %q", m.Health, m.Quit, m.OpenPath)
	}
	if m.Origin != "127.0.0.231:0" {
		t.Fatalf("origin = %q", m.Origin)
	}
}

func TestValidateAccepts(t *testing.T) {
	if err := validManifest(t).Validate(config.Default()); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejects(t *testing.T) {
	cfg := config.Default()
	cases := map[string]func(*Manifest){
		"name":      func(m *Manifest) { m.Name = "Not Valid" },
		"mode":      func(m *Manifest) { m.Mode = "sometimes" },
		"transport": func(m *Manifest) { m.Transport = "carrier-pigeon" },
		"command":   func(m *Manifest) { m.Command = "relative/app" },
		"health":    func(m *Manifest) { m.Health = "status" },
		"origin":    func(m *Manifest) { m.Origin = "192.0.2.10:41000" },
		"contract":  func(m *Manifest) { m.Contract = 99 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := validManifest(t)
			mutate(&m)
			if err := m.Validate(cfg); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestWriteLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	m := validManifest(t)
	m.Origin = "127.0.0.231:41001"
	path := filepath.Join(dir, m.Name+".yaml")
	if err := Write(path, m); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path, config.Default())
	if err != nil {
		t.Fatal(err)
	}
	if got.Origin != m.Origin || got.Name != m.Name || got.Command != m.Command {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestLoadRejectsWorldWritableManifest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("portable mode bits are not authoritative on Windows")
	}
	dir := t.TempDir()
	m := validManifest(t)
	path := filepath.Join(dir, m.Name+".yaml")
	if err := Write(path, m); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, config.Default()); err == nil || !strings.Contains(err.Error(), "group or world writable") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadDirChecksFileName(t *testing.T) {
	dir := t.TempDir()
	m := validManifest(t)
	if err := Write(filepath.Join(dir, "wrong-name.yaml"), m); err != nil {
		t.Fatal(err)
	}
	loaded, errs := LoadDir(dir, config.Default())
	if len(loaded) != 0 || len(errs) != 1 {
		t.Fatalf("loaded=%d errs=%d (%v)", len(loaded), len(errs), errs)
	}
}

func TestURL(t *testing.T) {
	m := validManifest(t)
	m.OpenPath = "/setup"
	if got := m.URL("127.0.0.231:41001"); got != "http://127.0.0.231:41001/setup" {
		t.Fatalf("url = %q", got)
	}
}

func TestMiseToolDefaultsToName(t *testing.T) {
	cfg := config.Default()
	m := Manifest{Name: "alpha", Mise: &Mise{Bin: testExe(t)}}
	m.ApplyDefaults(cfg)
	if m.Mise.Tool != "alpha" {
		t.Fatalf("tool = %q, want alpha", m.Mise.Tool)
	}
}

func TestLaunchMiseWithDir(t *testing.T) {
	dir := t.TempDir()
	m := Manifest{
		Contract: Contract,
		Name:     "alpha",
		Mise:     &Mise{Tool: "tk", Dir: dir, Bin: testExe(t)},
		Args:     []string{"serve"},
	}
	m.ApplyDefaults(config.Default())
	launch, err := m.Launch(TransportUnix, "/tmp/alpha.sock", "")
	if err != nil {
		t.Fatal(err)
	}
	if launch.Path != testExe(t) {
		t.Fatalf("path = %q", launch.Path)
	}
	want := []string{"-C", dir, "exec", "--", "tk", "serve", "--socket", "/tmp/alpha.sock"}
	if strings.Join(launch.Args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %#v, want %#v", launch.Args, want)
	}
	if launch.Dir != dir {
		t.Fatalf("dir = %q, want %q", launch.Dir, dir)
	}
	if launch.Env["MISE_NOT_FOUND_AUTO_INSTALL"] != "0" {
		t.Fatalf("env = %#v", launch.Env)
	}
}

func TestLaunchMiseGlobalUsesCwd(t *testing.T) {
	cwd := t.TempDir()
	m := Manifest{
		Contract: Contract,
		Name:     "alpha",
		Cwd:      cwd,
		Mise:     &Mise{Tool: "tk", Bin: testExe(t)},
		Args:     []string{"serve"},
	}
	m.ApplyDefaults(config.Default())
	launch, err := m.Launch(TransportTCP, "", "/tmp/alpha.ready")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(launch.Args, " ") != "exec -- tk serve --addr 127.0.0.1:0 --ready-file /tmp/alpha.ready" {
		t.Fatalf("args = %#v", launch.Args)
	}
	if launch.Dir != cwd {
		t.Fatalf("dir = %q, want %q", launch.Dir, cwd)
	}
}

func TestMiseValidation(t *testing.T) {
	cfg := config.Default()
	cases := map[string]func(*Manifest){
		"command and mise": func(m *Manifest) { m.Mise = &Mise{Tool: "tk", Bin: testExe(t)} },
		"unsafe tool":      func(m *Manifest) { m.Command = ""; m.Mise = &Mise{Tool: "tk;rm", Bin: testExe(t)} },
		"relative dir":     func(m *Manifest) { m.Command = ""; m.Mise = &Mise{Tool: "tk", Dir: "relative", Bin: testExe(t)} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := validManifest(t)
			mutate(&m)
			if err := m.Validate(cfg); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}
