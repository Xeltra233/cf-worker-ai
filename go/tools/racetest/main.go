// Cross-platform race detector command.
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
	cacheDirectory := filepath.Join(filepath.Dir(moduleDirectory), ".gocache")
	if err := os.MkdirAll(cacheDirectory, 0o755); err != nil {
		fatal(err)
	}
	compiler, err := findCCompiler()
	if err != nil {
		fatal(err)
	}

	command := tooling.Command("go", []string{"test", "-race", "./internal/gateway"}, map[string]string{
		"CGO_ENABLED": "1",
		"CC":          compiler,
		"GOCACHE":     cacheDirectory,
	})
	if err := command.Run(); err != nil {
		fatal(err)
	}
}

func findCCompiler() (string, error) {
	if configured := os.Getenv("RACE_CC"); configured != "" {
		return configured, nil
	}
	if configured := os.Getenv("CC"); configured != "" {
		return configured, nil
	}
	candidates := []string{"gcc", "clang", "cc"}
	if runtime.GOOS == "windows" {
		candidates = []string{"gcc.exe", "clang.exe", "cc.exe"}
	}
	for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
		for _, candidate := range candidates {
			path := filepath.Join(directory, candidate)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				absolute, err := filepath.Abs(path)
				if err != nil {
					return "", err
				}
				return absolute, nil
			}
		}
	}
	if runtime.GOOS == "windows" {
		patterns := []string{
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WinGet", "Packages", "BrechtSanders.WinLibs*", "mingw64", "bin", "gcc.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "miniconda3", "Library", "mingw-w64", "bin", "gcc.exe"),
			filepath.Join(os.Getenv("USERPROFILE"), "miniconda3", "Library", "mingw-w64", "bin", "gcc.exe"),
		}
		for _, pattern := range patterns {
			matches, err := filepath.Glob(pattern)
			if err != nil {
				return "", err
			}
			if len(matches) > 0 {
				return matches[0], nil
			}
		}
	}
	return "", fmt.Errorf("race detector requires a C compiler in PATH or RACE_CC")
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
