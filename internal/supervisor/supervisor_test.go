package supervisor_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TheFranconianCoder/portier/internal/manifest"
	"github.com/TheFranconianCoder/portier/internal/supervisor"
)

func newHelper(t *testing.T, idle time.Duration, transportName string) *supervisor.Supervisor {
	t.Helper()
	return newHelperWithEnv(t, idle, transportName, nil)
}

func newHelperWithEnv(t *testing.T, idle time.Duration, transportName string, extra map[string]string) *supervisor.Supervisor {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := map[string]string{"GO_WANT_HELPER": "1"}
	for key, value := range extra {
		env[key] = value
	}
	return supervisor.New(supervisor.Options{
		Manifest: manifest.Manifest{
			Contract:  manifest.Contract,
			Name:      "helper",
			Command:   exe,
			Args:      []string{"-test.run=TestHelperProcess", "--"},
			Mode:      manifest.ModeLazy,
			Transport: manifest.TransportUnix,
			Health:    "/api/v1/status",
			Quit:      "/api/v1/quit",
			OpenPath:  "/",
			Env:       env,
		},
		Origin:       "127.0.0.1:12345",
		Transport:    transportName,
		SocketPath:   filepath.Join(dir, "app.sock"),
		ReadyPath:    filepath.Join(dir, "app.ready"),
		LogPath:      filepath.Join(dir, "app.log"),
		StartTimeout: 5 * time.Second,
		StopTimeout:  2 * time.Second,
		IdleTimeout:  idle,
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func TestCloseIsTerminalDuringStop(t *testing.T) {
	sup := newHelperWithEnv(t, 0, "unix", map[string]string{"GO_WANT_SLOW_QUIT": "1"})
	sup.Start("test")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sup.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}

	done := make(chan struct{})
	go func() {
		sup.Close()
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for sup.Status().State != supervisor.StateStopping && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := sup.Status().State; got != supervisor.StateStopping {
		t.Fatalf("state before late Start = %s, want stopping", got)
	}
	sup.Start("late")
	<-done
	time.Sleep(100 * time.Millisecond)

	st := sup.Status()
	if st.State != supervisor.StateStopped || st.PID != 0 {
		t.Fatalf("late Start revived a closed supervisor: %+v", st)
	}
}

func TestSupervisorStartsReadyAndStops(t *testing.T) {
	sup := newHelper(t, 0, "unix")
	sup.Start("test")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sup.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	st := sup.Status()
	if st.State != supervisor.StateReady {
		t.Fatalf("state = %s", st.State)
	}
	if st.PID <= 0 {
		t.Fatalf("pid = %d", st.PID)
	}
	if st.AppVersion != "test" {
		t.Fatalf("app version = %q, want test", st.AppVersion)
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := sup.Status().State; got != supervisor.StateStopped {
		t.Fatalf("state after stop = %s", got)
	}
}

func TestLazyIdleStopKeepsAnActiveRequestAlive(t *testing.T) {
	sup := newHelper(t, 150*time.Millisecond, "unix")
	sup.Start("test")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sup.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}

	sup.BeginRequest()
	time.Sleep(250 * time.Millisecond)
	if got := sup.Status().State; got != supervisor.StateReady {
		t.Fatalf("state with an active request = %s", got)
	}
	sup.EndRequest()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sup.Status().State == supervisor.StateStopped {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state after idle timeout = %s", sup.Status().State)
}

func TestSupervisorTCPFallback(t *testing.T) {
	sup := newHelper(t, 0, "tcp")
	sup.Start("test")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sup.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	st := sup.Status()
	if st.State != supervisor.StateReady || st.Transport != "tcp" {
		t.Fatalf("status = %+v", st)
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER") != "1" {
		t.Skip("helper process")
	}
	socket, addr, readyFile := "", "", ""
	for i, arg := range os.Args {
		if i+1 >= len(os.Args) {
			continue
		}
		switch arg {
		case "--socket":
			socket = os.Args[i+1]
		case "--addr":
			addr = os.Args[i+1]
		case "--ready-file":
			readyFile = os.Args[i+1]
		}
	}
	var (
		ln  net.Listener
		err error
	)
	switch {
	case socket != "":
		_ = os.Remove(socket)
		ln, err = net.Listen("unix", socket)
	case addr != "":
		ln, err = net.Listen("tcp", addr)
		if err == nil && readyFile != "" {
			err = os.WriteFile(readyFile, []byte("PORTIER_ADDR="+ln.Addr().String()+"\n"), 0o600)
		}
	default:
		fmt.Fprintln(os.Stderr, "helper: missing --socket or --addr")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper: listen:", err)
		os.Exit(2)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"lifecycle":"ready","version":"test"}`)
	})
	var srv *http.Server
	mux.HandleFunc("/api/v1/quit", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		go func() {
			delay := 20 * time.Millisecond
			if os.Getenv("GO_WANT_SLOW_QUIT") == "1" {
				delay = 300 * time.Millisecond
			}
			time.Sleep(delay)
			_ = srv.Close()
		}()
	})
	srv = &http.Server{Handler: mux}
	_ = srv.Serve(ln)
	os.Exit(0)
}

func TestSupervisorMiseRunner(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	misePath := filepath.Join(dir, "mise")
	script := "#!/bin/sh\n" +
		"while [ \"$#\" -gt 0 ]; do\n" +
		"  case \"$1\" in\n" +
		"    -C) shift 2 ;;\n" +
		"    exec) shift ;;\n" +
		"    --) shift; break ;;\n" +
		"    *) shift ;;\n" +
		"  esac\n" +
		"done\n" +
		"[ \"$#\" -gt 0 ] && shift\n" +
		"exec \"" + exe + "\" \"$@\"\n"
	if err := os.WriteFile(misePath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sup := supervisor.New(supervisor.Options{
		Manifest: manifest.Manifest{
			Contract:  manifest.Contract,
			Name:      "mise-helper",
			Mise:      &manifest.Mise{Tool: "helper", Dir: dir, Bin: misePath},
			Args:      []string{"-test.run=TestHelperProcess", "--"},
			Mode:      manifest.ModeLazy,
			Transport: manifest.TransportUnix,
			Health:    "/api/v1/status",
			Quit:      "/api/v1/quit",
			OpenPath:  "/",
			Env:       map[string]string{"GO_WANT_HELPER": "1"},
		},
		Origin:       "127.0.0.1:12345",
		Transport:    "unix",
		SocketPath:   filepath.Join(dir, "app.sock"),
		ReadyPath:    filepath.Join(dir, "app.ready"),
		LogPath:      filepath.Join(dir, "app.log"),
		StartTimeout: 5 * time.Second,
		StopTimeout:  2 * time.Second,
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	sup.Start("test")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sup.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	if got := sup.Status().AppVersion; got != "test" {
		t.Fatalf("app version = %q", got)
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestStartInvalidatesPendingIdleStop(t *testing.T) {
	sup := newHelper(t, 50*time.Millisecond, "unix")
	sup.Start("test")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sup.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}

	// Arm the idle timer, then let a restart (or a new request) win the race.
	sup.BeginRequest()
	sup.EndRequest()
	sup.Start("restart")
	time.Sleep(150 * time.Millisecond)
	if got := sup.Status().State; got != supervisor.StateReady {
		t.Fatalf("state after a start raced the idle timer = %s, want ready", got)
	}
	if err := sup.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
