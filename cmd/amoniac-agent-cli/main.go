package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var version string

type exitError struct {
	code    int
	message string
}

func (e *exitError) Error() string {
	return e.message
}

type config struct {
	terminalID string
	runtimeDir string
	codexHome  string
}

func loadConfig() config {
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(os.Getenv("HOME"), ".codex")
	}
	return config{
		terminalID: os.Getenv("HC_TERMINAL_ID"),
		runtimeDir: os.Getenv("XDG_RUNTIME_DIR"),
		codexHome:  codexHome,
	}
}

func main() {
	os.Exit(run())
}

func run() int {
	command, err := newRootCommand(loadConfig()).ExecuteC()
	if err == nil {
		return 0
	}
	prefix := errorPrefix(command)
	var exit *exitError
	if errors.As(err, &exit) {
		if exit.message != "" {
			fmt.Fprintf(os.Stderr, "%s: %s\n", prefix, exit.message)
		}
		return exit.code
	}
	fmt.Fprintf(os.Stderr, "%s: %s\n", prefix, err)
	return 2
}

func pathErrorCause(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}
