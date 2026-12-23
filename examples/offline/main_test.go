package main

import (
	"bytes"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOffline(t *testing.T) {
	var out, logs bytes.Buffer
	if err := run(t.Context(), []string{"-ask", "SENTINEL question"}, &out, &logs); err != nil {
		t.Fatalf("%v\n%s", err, &logs)
	}
	for _, want := range []string{"Model: mock", "Hosting: local", "SENTINEL question", "scripted stand-in"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, &out)
		}
	}
	if strings.Contains(logs.String(), "SENTINEL") || strings.Contains(logs.String(), "stand-in") {
		t.Errorf("text in the log:\n%s", &logs)
	}
}

func TestArguments(t *testing.T) {
	for _, args := range [][]string{
		{"-model", "m"}, {"-ollama", "http://localhost:1"}, {"extra"},
		{"-ollama", "https://models.example", "-model", "m"}, // hosted
	} {
		if err := run(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

// It must be one file that needs nothing else on the machine.
func TestStaticBinary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("checks a Linux binary")
	}
	path := filepath.Join(t.TempDir(), "offline")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", path, ".")
	build.Env = append(build.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if libs := dynamic(t, path); len(libs) > 0 {
		t.Errorf("needs %q", libs)
	}
	cmd := exec.Command(path)
	cmd.Dir, cmd.Env = t.TempDir(), []string{"TMPDIR=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "scripted stand-in") {
		t.Errorf("%v\n%s", err, out)
	}
}
