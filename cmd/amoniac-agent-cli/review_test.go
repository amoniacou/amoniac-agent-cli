package main_test

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	hcRule    = `prefix_rule(pattern=["hc", "send"], decision="allow")`
	otherRule = `prefix_rule(pattern=["git", "status"], decision="allow")`
)

type reviewSetup struct {
	bin       string
	fake      string
	runtime   string
	codexHome string
	env       []string
	seen      map[string]bool
}

func newReviewSetup(t *testing.T) *reviewSetup {
	t.Helper()
	base := t.TempDir()
	s := &reviewSetup{
		bin:       filepath.Join(base, "bin"),
		fake:      filepath.Join(base, "fake"),
		runtime:   filepath.Join(base, "run"),
		codexHome: filepath.Join(base, "codex"),
		seen:      map[string]bool{},
	}
	for _, dir := range []string{s.bin, s.fake, s.runtime} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	self, err := os.Executable()
	require.NoError(t, err)
	for _, tool := range []string{"hc", "herdr-app"} {
		require.NoError(t, os.Symlink(self, filepath.Join(s.bin, tool)))
	}
	s.env = append(cleanEnvironment("HC_TERMINAL_ID", "FAKE_DIR", "PATH", "XDG_RUNTIME_DIR", "CODEX_HOME", "HOME"),
		"FAKE_DIR="+s.fake,
		"PATH="+s.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"XDG_RUNTIME_DIR="+s.runtime,
		"CODEX_HOME="+s.codexHome,
		"HOME="+filepath.Join(base, "home"),
	)
	s.writeCodexRules(t)
	return s
}

func (s *reviewSetup) herdrEnv() []string {
	return append(slices.Clone(s.env), "HC_TERMINAL_ID=t7")
}

func (s *reviewSetup) mark(t *testing.T, name, text string) {
	t.Helper()
	writeFile(t, s.fake, name, text)
}

func (s *reviewSetup) writeCodexRules(t *testing.T, rules ...string) {
	t.Helper()
	writeFile(t, s.codexHome, "rules/default.rules", strings.Join(rules, "\n")+"\n")
}

func (s *reviewSetup) run(t *testing.T, dir string, env []string, stdin string, args ...string) commandResult {
	t.Helper()
	return runBinary(t, binary, dir, env, stdin, append([]string{"review"}, args...)...)
}

func (s *reviewSetup) calls(t *testing.T) [][]string {
	t.Helper()
	file, err := os.Open(filepath.Join(s.fake, "calls.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	defer file.Close()
	var calls [][]string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var call []string
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &call))
		calls = append(calls, call)
	}
	require.NoError(t, scanner.Err())
	return calls
}

func (s *reviewSetup) findCall(t *testing.T, prefix ...string) []string {
	t.Helper()
	for _, call := range s.calls(t) {
		if len(call) >= len(prefix) && slices.Equal(call[:len(prefix)], prefix) {
			return call
		}
	}
	return nil
}

func (s *reviewSetup) newDirectories(t *testing.T) []string {
	t.Helper()
	parent := filepath.Join(s.runtime, "amoniac", "reviews", "t7")
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var found []string
	for _, entry := range entries {
		path := filepath.Join(parent, entry.Name())
		if !s.seen[path] {
			s.seen[path] = true
			found = append(found, path)
		}
	}
	return found
}

func (s *reviewSetup) start(t *testing.T, dir string, args ...string) (commandResult, string) {
	t.Helper()
	result := s.run(t, dir, s.herdrEnv(), "", append(append([]string{"start"}, args...), "claude")...)
	found := s.newDirectories(t)
	if len(found) == 0 {
		return result, ""
	}
	return result, readFile(t, filepath.Join(found[0], "review-prompt.md"))
}

func withoutVariable(env []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(item string) bool { return strings.HasPrefix(item, name+"=") })
}

func splitAtDashes(call []string) ([]string, []string) {
	index := slices.Index(call, "--")
	if index < 0 {
		return call, nil
	}
	return call[:index], call[index+1:]
}

func TestReviewEnv(t *testing.T) {
	s := newReviewSetup(t)
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{"none outside herdr", s.env, "none"},
		{"herdr with HC_TERMINAL_ID", s.herdrEnv(), "herdr"},
		{"none with tuios variables and no herdr", append(slices.Clone(s.env), "TUIOS_ENV=1", "TUIOS_PANE_ID=abcdef12"), "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := s.run(t, t.TempDir(), tt.env, "", "env")
			assert.Equal(t, 0, result.code)
			assert.Equal(t, tt.want, strings.TrimSpace(result.stdout))
		})
	}
}

func TestReviewCodexRules(t *testing.T) {
	s := newReviewSetup(t)

	t.Run("prints the two rule lines in herdr", func(t *testing.T) {
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "codex-rules")
		assert.Equal(t, 0, result.code)
		assert.Equal(t, []string{`host_executable(name="hc", paths=["` + filepath.Join(s.bin, "hc") + `"])`, hcRule}, strings.Split(strings.TrimSpace(result.stdout), "\n"))
	})

	t.Run("exits 3 outside herdr", func(t *testing.T) {
		result := s.run(t, t.TempDir(), s.env, "", "codex-rules")
		assert.Equal(t, 3, result.code)
		assert.Equal(t, "debate: herdr is necessary for a debate\n", result.stderr)
	})
}

func TestReviewRemovedTemplatesCommand(t *testing.T) {
	t.Run("the removed templates command exits 2 with the debate prefix", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "templates")
		assert.Equal(t, 2, result.code)
		assert.True(t, strings.HasPrefix(result.stderr, "debate: "), result.stderr)
	})
}

func TestReviewStart(t *testing.T) {
	t.Run("exits 3 outside herdr and runs no tool", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, true), s.env, "", "start", "diff", "claude")
		assert.Equal(t, 3, result.code)
		assert.Nil(t, s.calls(t))
	})

	for _, tt := range []struct {
		name  string
		args  []string
		shown string
	}{
		{"refuses gemini", []string{"start", "diff", "gemini"}, "gemini"},
		{"refuses two agents", []string{"start", "diff", "claude,codex"}, "claude, codex"},
		{"refuses no agent", []string{"start", "diff"}, "none"},
		{"refuses no arguments", []string{"start"}, "none"},
		{"refuses an empty agent list", []string{"start", "diff", " , "}, "none"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newReviewSetup(t)
			result := s.run(t, newRepository(t, true), s.herdrEnv(), "", tt.args...)
			assert.Equal(t, 2, result.code)
			assert.Equal(t, "debate: the debate needs exactly one reviewer, claude or codex, not: "+tt.shown+"\n", result.stderr)
			assert.Nil(t, s.calls(t))
		})
	}

	t.Run("accepts an agent with an empty item after a comma", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude,")
		assert.Equal(t, 0, result.code, result.stderr)
	})

	for _, rule := range []string{otherRule, `prefix_rule(pattern=["rm"], decision="allow")`} {
		t.Run("refuses codex without the hc rule, with "+rule, func(t *testing.T) {
			s := newReviewSetup(t)
			s.writeCodexRules(t, rule)
			result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "codex")
			assert.Equal(t, 2, result.code)
			assert.Contains(t, result.stderr, "/amoniac:setup-review")
			assert.Nil(t, s.calls(t))
		})
	}

	t.Run("reads the codex rules from HOME without CODEX_HOME", func(t *testing.T) {
		s := newReviewSetup(t)
		s.writeCodexRules(t, otherRule)
		writeFile(t, filepath.Join(filepath.Dir(s.bin), "home"), ".codex/rules/default.rules", hcRule+"\n")
		env := append(withoutVariable(s.herdrEnv(), "CODEX_HOME"), "CODEX_HOME=")
		result := s.run(t, newRepository(t, true), env, "", "start", "diff", "codex")
		assert.Equal(t, 0, result.code, result.stderr)
	})

	t.Run("exits 2 without XDG_RUNTIME_DIR", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, true), withoutVariable(s.herdrEnv(), "XDG_RUNTIME_DIR"), "", "start", "diff", "claude")
		assert.Equal(t, 2, result.code)
		assert.Equal(t, "debate: XDG_RUNTIME_DIR is not set\n", result.stderr)
		assert.Nil(t, s.calls(t))
	})

	t.Run("exits 1 on a clean tree", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, false), s.herdrEnv(), "", "start", "diff", "claude")
		assert.Equal(t, 1, result.code)
		assert.Equal(t, "No changes to review.", strings.TrimSpace(result.stdout))
		assert.Nil(t, s.calls(t))
	})

	t.Run("an agent without a subject reviews the diff", func(t *testing.T) {
		s := newReviewSetup(t)
		result, sent := s.start(t, newPromptRepository(t))
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, sent, "git diff HEAD -- main.go main_test.go\n")
	})

	t.Run("exits 2 for a missing plan", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "plan", "docs/plans/missing.md", "claude")
		assert.Equal(t, 2, result.code)
		assert.Nil(t, s.calls(t))
	})

	t.Run("plan without a file is a usage error", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "plan")
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "plan needs the path")
	})

	t.Run("starts claude in herdr", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newRepository(t, true)
		result := s.run(t, repository, s.herdrEnv(), "", "start", "diff", "claude")
		require.Equal(t, 0, result.code, result.stderr)

		directories := s.newDirectories(t)
		require.Len(t, directories, 1)
		directory := directories[0]
		promptFile := filepath.Join(directory, "review-prompt.md")
		assert.True(t, strings.HasPrefix(directory, filepath.Join(s.runtime, "amoniac", "reviews", "t7")+string(os.PathSeparator)))
		assert.Contains(t, readFile(t, promptFile), "git diff HEAD --")

		options, agent := splitAtDashes(s.findCall(t, "hc", "run"))
		assert.Equal(t, []string{"hc", "run", "--bg", "--json", "--name", "review-claude-t7", "--label", "herdr.space=sp1", "--label", "herdr.tab=tb1", "--cwd", repository}, options)
		require.NotEmpty(t, agent)
		question := agent[len(agent)-1]
		assert.Equal(t, []string{
			"claude", "--permission-mode", "dontAsk", "--allowedTools",
			"Read", "Glob", "Grep", "Skill", "Edit(/" + directory + "/**)", "Bash(hc send:*)", "Bash(git diff:*)", "Bash(git log:*)",
			"WebFetch", "WebSearch", "Bash(firecrawl scrape:*)", "Bash(firecrawl search:*)", "mcp__claude_ai_Firecrawl__*",
			"--", question,
		}, agent)
		assert.True(t, strings.HasPrefix(question, "You are the reviewer in an /amoniac:review debate."), question)
		assert.Contains(t, question, "Read the file "+promptFile+" and do the review")
		assert.Contains(t, question, directory+"/review-1.md")
		assert.True(t, strings.HasSuffix(question, "hc send t7 'review-1 done'"), question)
		assert.Nil(t, s.findCall(t, "herdr-app"))

		assert.NotContains(t, result.stdout, "{{")
		assert.Contains(t, result.stdout, "# Debate with review-claude-t7")
		assert.Contains(t, result.stdout, "hc read t99")
		assert.Contains(t, result.stdout, "amoniac-agent-cli review ask t99 "+directory+" N")
		assert.Contains(t, result.stdout, "Stop the debate after round 3")
		assert.Contains(t, result.stdout, "**Disputed:**")
		assert.Contains(t, result.stdout, "## Step 3: The user approves the findings")
		assert.Contains(t, result.stdout, "amoniac-agent-cli review ask t99 "+directory+" 4")
		assert.Contains(t, result.stdout, "this reviewer is **blocked**")
		assert.Contains(t, result.stdout, "amoniac-agent-cli review answer "+directory+" N")
		assert.NotContains(t, result.stdout, "Step 0")
	})

	t.Run("starts codex with a free name and its own directory", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newRepository(t, true)
		require.Equal(t, 0, s.run(t, repository, s.herdrEnv(), "", "start", "diff", "claude").code)
		claudeDirectory := s.newDirectories(t)[0]

		s.writeCodexRules(t, hcRule)
		s.mark(t, "hc.taken", "review-codex-t7")
		require.NoError(t, os.Remove(filepath.Join(s.fake, "calls.jsonl")))
		result := s.run(t, repository, s.herdrEnv(), "", "start", "diff", "codex")
		require.Equal(t, 0, result.code, result.stderr)
		directory := s.newDirectories(t)[0]
		assert.NotEqual(t, claudeDirectory, directory)

		options, agent := splitAtDashes(s.findCall(t, "hc", "run"))
		assert.Equal(t, "review-codex-t7-2", options[slices.Index(options, "--name")+1])
		require.NotEmpty(t, agent)
		question := agent[len(agent)-1]
		assert.Equal(t, []string{
			"codex", "--no-daemon",
			"-c", "approval_policy=never",
			"-c", `web_search="live"`,
			"-c", `default_permissions="amoniac-review"`,
			"-c", `permissions.amoniac-review={extends=":read-only", filesystem={"` + directory + `"="write"}, network={enabled=true}}`,
			question,
		}, agent)
		assert.True(t, strings.HasPrefix(question, "You are the reviewer in an /amoniac:review debate."), question)
	})

	t.Run("reuses the name of a finished reviewer", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.finished", "review-claude-t7")
		require.Equal(t, 0, s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude").code)
		options, _ := splitAtDashes(s.findCall(t, "hc", "run"))
		assert.Equal(t, "review-claude-t7", options[slices.Index(options, "--name")+1])
	})

	t.Run("puts the reviewer in the space of an author with only a space label", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.space-only", "")
		require.Equal(t, 0, s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude").code)
		options, _ := splitAtDashes(s.findCall(t, "hc", "run"))
		assert.Equal(t, 1, strings.Count(strings.Join(options, " "), "--label"))
		assert.Contains(t, options, "herdr.space=sp1")
		assert.Nil(t, s.findCall(t, "herdr-app"))
	})

	t.Run("shows the pane to the right for an author without herdr labels", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.no-labels", "")
		s.mark(t, "herdr-app.misses", "2")
		result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude")
		assert.Equal(t, 0, result.code)
		options, _ := splitAtDashes(s.findCall(t, "hc", "run"))
		assert.NotContains(t, options, "--label")
		var keeps [][]string
		for _, call := range s.calls(t) {
			if len(call) >= 3 && slices.Equal(call[:3], []string{"herdr-app", "do", "terminal.keep"}) {
				keeps = append(keeps, call)
			}
		}
		require.Len(t, keeps, 3)
		assert.Equal(t, []string{"herdr-app", "do", "terminal.keep", "--terminal", "t99", "--place", "right"}, keeps[2])
		assert.NotContains(t, result.stderr, "did not show its pane")
	})

	t.Run("exits 2 when hc get fails", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.get-error", "")
		result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude")
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "cannot open core lock")
		assert.Nil(t, s.findCall(t, "hc", "run"))
	})

	t.Run("exits 2 when hc run fails", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.fail", "")
		result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude")
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "no core")
	})

	t.Run("reuses the name of a stopped reviewer", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.stopped", "review-claude-t7")
		require.Equal(t, 0, s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude").code)
		options, _ := splitAtDashes(s.findCall(t, "hc", "run"))
		assert.Equal(t, "review-claude-t7", options[slices.Index(options, "--name")+1])
	})

	for _, tt := range []struct {
		name   string
		mark   string
		how    string
		stderr string
	}{
		{"exits 2 when hc get of the reviewer name fails with output", "hc.get-reviewer-error", "", "debate: hc get failed (exit 5): cannot open core lock\n"},
		{"exits 2 when hc get of the reviewer name is killed", "hc.get-reviewer-error", "killed", "debate: hc get failed (exit -1): cannot open core lock\n"},
		{"exits 2 when hc get of the author fails with output", "hc.get-author-error", "", "debate: hc get failed (exit 5): cannot open core lock\n"},
		{"exits 2 when hc get of the author is killed", "hc.get-author-error", "killed", "debate: hc get failed (exit -1): cannot open core lock\n"},
		{"exits 2 when hc run fails with output", "hc.run-code", "", `debate: hc run failed (exit 5): {"address": "t99", "agent": "claude", "state": "live", "turn": 0}` + "\n"},
		{"exits 2 when hc run is killed", "hc.run-code", "killed", `debate: hc run failed (exit -1): {"address": "t99", "agent": "claude", "state": "live", "turn": 0}` + "\n"},
		{"exits 2 when hc run gives no address", "hc.run-no-address", "", `debate: hc run failed (exit 0): {"state": "live"}` + "\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newReviewSetup(t)
			s.mark(t, tt.mark, tt.how)
			result := s.run(t, newRepository(t, true), s.herdrEnv(), "", "start", "diff", "claude")
			assert.Equal(t, 2, result.code)
			assert.Equal(t, tt.stderr, result.stderr)
		})
	}

	t.Run("exits 2 when herdr-app is not on PATH", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.no-labels", "")
		tools := t.TempDir()
		git, err := exec.LookPath("git")
		require.NoError(t, err)
		require.NoError(t, os.Symlink(git, filepath.Join(tools, "git")))
		require.NoError(t, os.Symlink(filepath.Join(s.bin, "hc"), filepath.Join(tools, "hc")))
		env := append(withoutVariable(s.herdrEnv(), "PATH"), "PATH="+tools)
		result := s.run(t, newRepository(t, true), env, "", "start", "diff", "claude")
		assert.Equal(t, 2, result.code)
		assert.Equal(t, "debate: herdr-app is not on PATH\n", result.stderr)
	})

	for _, tt := range []struct {
		name    string
		mark    string
		value   string
		message string
	}{
		{"fails", "herdr-app.misses", "1000", `{"error": "no running terminal"}`},
		{"is killed", "herdr-app.killed", "killed", `{"error": "killed"}`},
	} {
		t.Run("warns when herdr-app "+tt.name+" for 10 seconds", func(t *testing.T) {
			s := newReviewSetup(t)
			s.mark(t, "hc.no-labels", "")
			s.mark(t, tt.mark, tt.value)
			repository := newRepository(t, true)
			started := time.Now()
			result := s.run(t, repository, s.herdrEnv(), "", "start", "diff", "claude")
			assert.GreaterOrEqual(t, time.Since(started), 9*time.Second)
			assert.Equal(t, 0, result.code, result.stderr)
			assert.Equal(t, "debate: the reviewer runs, but herdr-app did not show its pane: "+tt.message+"\n", result.stderr)
			keeps := 0
			for _, call := range s.calls(t) {
				if call[0] == "herdr-app" {
					keeps++
				}
			}
			assert.LessOrEqual(t, keeps, 22)
		})
	}
}

func TestReviewAsk(t *testing.T) {
	t.Run("round 1 sends the review question", func(t *testing.T) {
		s := newReviewSetup(t)
		directory := t.TempDir()
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "ask", "t99", directory, "1")
		assert.Equal(t, 0, result.code, result.stderr)
		sent := s.findCall(t, "hc", "send")
		require.Len(t, sent, 4)
		assert.True(t, strings.HasPrefix(sent[3], "Read the file "+directory+"/review-prompt.md"), sent[3])
	})

	t.Run("round 2 sends the question from stdin with the reply instructions", func(t *testing.T) {
		s := newReviewSetup(t)
		question := "Round 2. Finding 1 is wrong: `parse()` doesn't read the user's file, and $HOME stays."
		result := s.run(t, t.TempDir(), s.herdrEnv(), question, "ask", "t99", "/run/x/d1", "2")
		assert.Equal(t, 0, result.code, result.stderr)
		assert.Equal(t, "Round 2 sent to t99.\n", result.stdout)
		sent := s.findCall(t, "hc", "send")
		require.Len(t, sent, 4)
		assert.Equal(t, []string{"hc", "send", "t99"}, sent[:3])
		assert.True(t, strings.HasPrefix(sent[3], question+" "), sent[3])
		assert.Contains(t, sent[3], "/run/x/d1/review-2.md")
		assert.True(t, strings.HasSuffix(sent[3], "hc send t7 'review-2 done'"), sent[3])
	})

	t.Run("exits 2 without a question and sends nothing", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.herdrEnv(), "  \n", "ask", "t99", "/run/x/d1", "2")
		assert.Equal(t, 2, result.code)
		assert.Nil(t, s.calls(t))
	})

	t.Run("exits 2 outside herdr and sends nothing", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.env, "", "ask", "t99", "/run/x/d1", "1")
		assert.Equal(t, 2, result.code)
		assert.Equal(t, "debate: herdr is necessary for a debate\n", result.stderr)
		assert.Nil(t, s.calls(t))
	})

	for _, tt := range []struct {
		name string
		how  string
		code string
	}{
		{"exits 2 when hc send fails", "", "4"},
		{"exits 2 when hc send is killed", "killed", "-1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newReviewSetup(t)
			s.mark(t, "hc.send-fail", tt.how)
			result := s.run(t, t.TempDir(), s.herdrEnv(), "", "ask", "t99", "/run/x/d1", "1")
			assert.Equal(t, 2, result.code)
			assert.Equal(t, "debate: hc send failed (exit "+tt.code+"): terminal t99 is gone\n", result.stderr)
			assert.Empty(t, result.stdout)
		})
	}

	t.Run("exits 2 for a round that is not 1 or more", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.herdrEnv(), "x", "ask", "t99", "/run/x/d1", "0")
		assert.Equal(t, 2, result.code)
		assert.Nil(t, s.calls(t))
	})
}

func TestReviewAnswer(t *testing.T) {
	s := newReviewSetup(t)
	directory := t.TempDir()
	writeFile(t, directory, "review-2.md", "KEEP 1: it's right.\n")

	t.Run("prints the answer file", func(t *testing.T) {
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "answer", directory, "2")
		assert.Equal(t, 0, result.code)
		assert.Equal(t, "KEEP 1: it's right.\n\n", result.stdout)
	})

	t.Run("exits 1 when the reviewer did not write it yet", func(t *testing.T) {
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "answer", directory, "3")
		assert.Equal(t, 1, result.code)
		assert.Contains(t, result.stderr, "debate: no answer file")
	})
}

func TestReviewClose(t *testing.T) {
	t.Run("ends a live reviewer of this terminal", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.parent", "t7")
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "close", "t99")
		assert.Equal(t, 0, result.code, result.stderr)
		assert.Equal(t, "Closed the reviewer t99.\n", result.stdout)
		assert.Equal(t, [][]string{{"hc", "get", "t99", "--json"}, {"hc", "kill", "t99"}}, s.calls(t))
	})

	t.Run("refuses a terminal of a different author and ends nothing", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.parent", "t8")
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "close", "t99")
		assert.Equal(t, 2, result.code)
		assert.Equal(t, "debate: t99 is not a reviewer of this terminal\n", result.stderr)
		assert.Nil(t, s.findCall(t, "hc", "kill"))
	})

	t.Run("refuses a terminal without a parent", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "close", "t99")
		assert.Equal(t, 2, result.code)
		assert.Nil(t, s.findCall(t, "hc", "kill"))
	})

	t.Run("does not end a reviewer that already finished", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.parent", "t7")
		s.mark(t, "hc.finished", "t99")
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "close", "t99")
		assert.Equal(t, 0, result.code, result.stderr)
		assert.Equal(t, "The reviewer t99 is already closed.\n", result.stdout)
		assert.Nil(t, s.findCall(t, "hc", "kill"))
	})

	t.Run("exits 2 outside herdr and runs no tool", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.env, "", "close", "t99")
		assert.Equal(t, 2, result.code)
		assert.Equal(t, "debate: herdr is necessary for a debate\n", result.stderr)
		assert.Nil(t, s.calls(t))
	})

	t.Run("exits 2 when hc get fails", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.get-error", "")
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "close", "t99")
		assert.Equal(t, 2, result.code)
		assert.Equal(t, "debate: hc get failed (exit 5): cannot open core lock\n", result.stderr)
		assert.Nil(t, s.findCall(t, "hc", "kill"))
	})

	t.Run("exits 2 when hc kill fails", func(t *testing.T) {
		s := newReviewSetup(t)
		s.mark(t, "hc.parent", "t7")
		s.mark(t, "hc.kill-fail", "")
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "close", "t99")
		assert.Equal(t, 2, result.code)
		assert.Equal(t, "debate: hc kill failed (exit 4): terminal t99 is gone\n", result.stderr)
		assert.Empty(t, result.stdout)
	})

	t.Run("needs the reviewer", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.herdrEnv(), "", "close")
		assert.Equal(t, 2, result.code)
		assert.True(t, strings.HasPrefix(result.stderr, "debate: "), result.stderr)
		assert.Nil(t, s.calls(t))
	})
}
