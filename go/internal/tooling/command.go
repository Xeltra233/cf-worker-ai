// Package tooling provides cross-platform helpers for repository build commands.
package tooling

import (
	"os"
	"os/exec"
	"strings"
)

func Command(name string, arguments []string, overrides map[string]string) *exec.Cmd {
	command := exec.Command(name, arguments...)
	environment := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		key, _, found := strings.Cut(entry, "=")
		if found && hasOverride(overrides, key) {
			continue
		}
		environment = append(environment, entry)
	}
	for key, value := range overrides {
		environment = append(environment, key+"="+value)
	}
	command.Env = environment
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	command.Stdin = os.Stdin
	return command
}

func hasOverride(overrides map[string]string, candidate string) bool {
	for key := range overrides {
		if strings.EqualFold(key, candidate) {
			return true
		}
	}
	return false
}
