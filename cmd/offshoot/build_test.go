package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above test working directory")
		}
		dir = parent
	}
}

func TestCrossCompile(t *testing.T) {
	root := repoRoot(t)
	targets := []struct{ goos, goarch string }{
		{"windows", "amd64"},
		{"linux", "amd64"},
		{"darwin", "arm64"},
	}
	for _, tg := range targets {
		tg := tg
		t.Run(tg.goos+"_"+tg.goarch, func(t *testing.T) {
			env := append(os.Environ(), "CGO_ENABLED=0", "GOOS="+tg.goos, "GOARCH="+tg.goarch)
			// The explicit build of the binary keeps this test from passing
			// vacuously while cmd/offshoot has no main package.
			bin := filepath.Join(t.TempDir(), "offshoot.out")
			for _, args := range [][]string{
				{"build", "./..."},
				{"build", "-o", bin, "./cmd/offshoot"},
			} {
				cmd := exec.Command("go", args...)
				cmd.Dir = root
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("go %s for %s/%s failed: %v\n%s", strings.Join(args, " "), tg.goos, tg.goarch, err, strings.TrimSpace(string(out)))
				}
			}
		})
	}
}
