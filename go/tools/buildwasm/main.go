// Cross-platform Go/Wasm build command.
package main

import (
	"fmt"
	"io"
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

	wasmEnvironment := map[string]string{
		"CGO_ENABLED": "0",
		"GOARCH":      "wasm",
		"GOCACHE":     cacheDirectory,
		"GOOS":        "js",
	}
	compileSharedPackages := tooling.Command("go", []string{
		"build",
		"-trimpath",
		"./internal/cloudflareai",
		"./internal/gateway",
		"./internal/jsonx",
		"./internal/normalize",
		"./internal/sse",
		"./internal/workerbridge",
	}, wasmEnvironment)
	if err := compileSharedPackages.Run(); err != nil {
		fatal(err)
	}

	command := tooling.Command("go", []string{
		"build",
		"-trimpath",
		"-gcflags=all=-l",
		"-ldflags=-s -w",
		"-o", filepath.Join(buildDirectory, "app.wasm"),
		"./cmd/worker",
	}, wasmEnvironment)
	if err := command.Run(); err != nil {
		fatal(err)
	}

	wasmRuntime, err := findWasmRuntime(runtime.GOROOT())
	if err != nil {
		fatal(err)
	}
	if err := copyFile(wasmRuntime, filepath.Join(buildDirectory, "wasm_exec.js")); err != nil {
		fatal(err)
	}
	for _, asset := range []string{"bridge.mjs", "worker.mjs"} {
		if err := copyFile(
			filepath.Join(repositoryDirectory, "worker", asset),
			filepath.Join(buildDirectory, asset),
		); err != nil {
			fatal(err)
		}
	}
}

func findWasmRuntime(goRoot string) (string, error) {
	for _, candidate := range []string{
		filepath.Join(goRoot, "lib", "wasm", "wasm_exec.js"),
		filepath.Join(goRoot, "misc", "wasm", "wasm_exec.js"),
	} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("official wasm_exec.js was not found under %s", goRoot)
}

func copyFile(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()

	output, err := os.Create(destination)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		return err
	}
	return output.Close()
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
