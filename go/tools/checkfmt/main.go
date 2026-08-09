// Formatting verifier used by the npm quality gate.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
)

func main() {
	write := flag.Bool("write", false, "write formatted Go source files")
	flag.Parse()

	unformatted := false
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".wrangler", "build", "dist", "node_modules":
				if path != "." {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}

		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		formatted, err := format.Source(source)
		if err != nil {
			return fmt.Errorf("format %s: %w", path, err)
		}
		if !bytes.Equal(source, formatted) {
			fmt.Println(path)
			if *write {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if err := os.WriteFile(path, formatted, info.Mode().Perm()); err != nil {
					return err
				}
			} else {
				unformatted = true
			}
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if unformatted {
		os.Exit(1)
	}
}
