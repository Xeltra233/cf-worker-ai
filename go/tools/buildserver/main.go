// Cross-platform native server build command.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/xeltra233/cf-worker-ai/internal/tooling"
)

func main() {
	moduleDirectory, err := os.Getwd()
	if err != nil {
		fatal(err)
	}
	repositoryDirectory := filepath.Dir(moduleDirectory)
	cacheDirectory := filepath.Join(repositoryDirectory, ".gocache")
	buildDirectory := filepath.Join(repositoryDirectory, "build")
	if err := os.MkdirAll(cacheDirectory, 0o755); err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(buildDirectory, 0o755); err != nil {
		fatal(err)
	}

	name := "cf-worker-ai"
	targetOS := os.Getenv("GOOS")
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	if targetOS == "windows" {
		name += ".exe"
	}

	command := tooling.Command("go", []string{
		"build",
		"-trimpath",
		"-ldflags=-s -w",
		"-o", filepath.Join(buildDirectory, name),
		"./cmd/server",
	}, map[string]string{
		"GOCACHE": cacheDirectory,
	})
	if err := command.Run(); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
