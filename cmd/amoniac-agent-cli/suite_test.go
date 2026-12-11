package main_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

var binary string

func TestMain(m *testing.M) {
	switch name := filepath.Base(os.Args[0]); name {
	case "hc", "herdr-app":
		os.Exit(runFakeTool(name, os.Args[1:]))
	}
	dir, err := os.MkdirTemp("", "amoniac-agent-cli-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary, err = buildBinary(dir, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func buildBinary(dir, version string) (string, error) {
	path := filepath.Join(dir, "amoniac-agent-cli")
	args := []string{"build", "-o", path}
	if version != "" {
		args = append(args, "-ldflags", "-X main.version="+version)
	}
	output, err := exec.Command("go", append(args, ".")...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build: %w\n%s", err, output)
	}
	return path, nil
}

func runFakeTool(name string, args []string) int {
	fake := os.Getenv("FAKE_DIR")
	exists := func(file string) bool {
		_, err := os.Stat(filepath.Join(fake, file))
		return err == nil
	}
	words := func(file string) []string {
		data, _ := os.ReadFile(filepath.Join(fake, file))
		return strings.Fields(string(data))
	}
	fail := func(marker string, code int) int {
		if slices.Contains(words(marker), "killed") {
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
		return code
	}
	call, _ := json.Marshal(append([]string{name}, args...))
	calls, err := os.OpenFile(filepath.Join(fake, "calls.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	fmt.Fprintf(calls, "%s\n", call)
	calls.Close()

	switch {
	case name == "hc" && len(args) > 1 && args[0] == "get":
		if exists("hc.get-error") {
			fmt.Fprintln(os.Stderr, "cannot open core lock")
			return 5
		}
		target := args[1]
		reviewer := strings.HasPrefix(target, "review-")
		marker := "hc.get-author-error"
		if reviewer {
			marker = "hc.get-reviewer-error"
		}
		if exists(marker) {
			fmt.Println(`{"address": "t51", "state": "finished", "labels": {"herdr.space": "sp1"}}`)
			fmt.Fprintln(os.Stderr, "cannot open core lock")
			return fail(marker, 5)
		}
		switch {
		case slices.Contains(words("hc.stopped"), target):
			fmt.Println(`{"address": "t52", "state": "stopped"}`)
			return 0
		case slices.Contains(words("hc.taken"), target):
			fmt.Println(`{"address": "t50", "state": "live"}`)
			return 0
		case slices.Contains(words("hc.finished"), target):
			reply, _ := json.Marshal(map[string]any{"address": "t51", "state": "finished", "parent": strings.Join(words("hc.parent"), "")})
			fmt.Println(string(reply))
			return 0
		case strings.HasPrefix(target, "review-"):
			return 3
		}
		labels := map[string]string{"herdr.space": "sp1", "herdr.tab": "tb1"}
		if exists("hc.no-labels") {
			labels = map[string]string{}
		}
		if exists("hc.space-only") {
			labels = map[string]string{"herdr.space": "sp1"}
		}
		reply, _ := json.Marshal(map[string]any{"address": target, "state": "live", "labels": labels, "parent": strings.Join(words("hc.parent"), "")})
		fmt.Println(string(reply))
	case name == "hc" && len(args) > 0 && args[0] == "kill":
		if exists("hc.kill-fail") {
			fmt.Fprintln(os.Stderr, "terminal t99 is gone")
			return 4
		}
	case name == "hc" && len(args) > 0 && args[0] == "run":
		if exists("hc.fail") {
			fmt.Fprintln(os.Stderr, "no core")
			return 5
		}
		if exists("hc.run-no-address") {
			fmt.Println(`{"state": "live"}`)
			return 0
		}
		fmt.Println(`{"address": "t99", "agent": "claude", "state": "live", "turn": 0}`)
		if exists("hc.run-code") {
			return fail("hc.run-code", 5)
		}
	case name == "hc" && len(args) > 0 && args[0] == "send":
		if exists("hc.send-fail") {
			fmt.Fprintln(os.Stderr, "terminal t99 is gone")
			return fail("hc.send-fail", 4)
		}
	case name == "herdr-app":
		if exists("herdr-app.killed") {
			fmt.Println(`{"error": "killed"}`)
			return fail("herdr-app.killed", 1)
		}
		missesFile := filepath.Join(fake, "herdr-app.misses")
		data, _ := os.ReadFile(missesFile)
		misses, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		if misses > 0 {
			os.WriteFile(missesFile, []byte(strconv.Itoa(misses-1)), 0o644)
			fmt.Println(`{"error": "no running terminal"}`)
			return 1
		}
		fmt.Println(`{"pending": true}`)
	}
	return 0
}

type commandResult struct {
	code   int
	stdout string
	stderr string
}

func runBinary(t *testing.T, path, dir string, env []string, stdin string, args ...string) commandResult {
	t.Helper()
	command := exec.Command(path, args...)
	command.Dir = dir
	command.Env = env
	command.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatalf("run %s: %v", path, err)
	}
	return commandResult{code: command.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}
}

func writeFile(t *testing.T, root, path, text string) string {
	t.Helper()
	full := filepath.Join(root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(text), 0o644))
	return full
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func runGit(t *testing.T, root string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	command.Dir = root
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
}

func newRepository(t *testing.T, changed bool) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runGit(t, root, "init", "-q")
	writeFile(t, root, "main.go", "package main\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "init")
	if changed {
		writeFile(t, root, "main.go", "package main\n\nfunc main() {}\n")
	}
	return root
}

func cleanEnvironment(drop ...string) []string {
	var env []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if !slices.Contains(drop, key) {
			env = append(env, item)
		}
	}
	return env
}
