package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TheFranconianCoder/portier/internal/control"
)

func TestTopFrameRedrawsInPlace(t *testing.T) {
	frame := topFrame([]control.AppStatus{{
		Name: "alpha", Mode: "lazy", State: "ready",
		Origin: "127.0.0.1:40000", Transport: "unix",
	}}, nil, time.Second)
	if !strings.HasPrefix(frame, "\033[H") {
		t.Fatalf("frame does not start at home: %q", frame)
	}
	if strings.Contains(frame, "\033[2J") {
		t.Fatalf("frame clears the whole screen: %q", frame)
	}
	for _, want := range []string{"alpha", "127.0.0.1:40000", "Ctrl-C to quit", "\033[J"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("frame missing %q: %q", want, frame)
		}
	}
}

func TestTopFrameShowsDaemonError(t *testing.T) {
	frame := topFrame(nil, errors.New("no daemon"), time.Second)
	if !strings.Contains(frame, "not running") || !strings.Contains(frame, "no daemon") {
		t.Fatalf("frame = %q", frame)
	}
}

func TestTableTextEmptyHasHeader(t *testing.T) {
	if !strings.Contains(tableText(nil), "NAME") {
		t.Fatal("empty table lost its header")
	}
}

func TestBinaryCheckRejectsAnOldDaemon(t *testing.T) {
	check := binaryCheck(control.DoctorReport{})
	if check.OK {
		t.Fatalf("check = %+v, want a failure for a daemon without an executable", check)
	}
	if !strings.Contains(check.Detail, "portier restart") {
		t.Fatalf("detail = %q", check.Detail)
	}
}

func TestTopFrameErasesTheLineAboveTheFooter(t *testing.T) {
	// When a fourth app appears, the footer moves down one line. The line the
	// old footer occupied becomes the separator and must be erased, otherwise
	// the previous footer stays visible above the new one.
	apps := []control.AppStatus{
		{Name: "crowsnest", Mode: "lazy", State: "stopped"},
		{Name: "roughcast", Mode: "lazy", State: "stopped"},
		{Name: "tachograph", Mode: "eager", State: "ready"},
	}
	frame := topFrame(apps, nil, time.Second)
	if strings.Contains(frame, "\n\n") {
		t.Fatalf("frame leaves an un-erased blank line: %q", frame)
	}
	if !strings.Contains(frame, "\033[K\n\033[K\nrefresh") {
		t.Fatalf("separator before the footer is not erased: %q", frame)
	}
}
