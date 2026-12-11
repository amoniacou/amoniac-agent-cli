package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	loadLinePrefix = "Load these skills before you read the code, and apply them: "
	loadLineSuffix = ". Without a Skill tool, read the SKILL.md of each skill."
)

func newPromptRepository(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runGit(t, root, "init", "-q")
	writeFile(t, root, "main.go", "package main\n")
	writeFile(t, root, "main_test.go", "package main\n")
	writeFile(t, root, "app.rb", "puts 1\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "init")
	writeFile(t, root, "main.go", "package main\n\nfunc Run() {}\n")
	writeFile(t, root, "main_test.go", "package main\n\nfunc TestRun() {}\n")
	writeFile(t, root, "tools/gen.py", "print(1)\n")
	writeFile(t, root, "vendor/lib/lib.go", "package lib\n")
	writeFile(t, root, "go.lock", "x\n")
	return root
}

func writeJSON(t *testing.T, root, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	writeFile(t, root, path, string(data))
}

func TestReviewPromptDiff(t *testing.T) {
	t.Run("default skills, languages and the changed files", func(t *testing.T) {
		s := newReviewSetup(t)
		result, sent := s.start(t, newPromptRepository(t), "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, sent, loadLinePrefix+"amoniac:principles, amoniac:naming, amoniac:go-best-practices, amoniac:testing"+loadLineSuffix+"\n")
		assert.NotContains(t, sent, `<rules name="amoniac:`)
		assert.Contains(t, sent, `<rules name="python">`)
		assert.NotContains(t, sent, `<rules name="ruby">`)
		assert.Contains(t, sent, "git diff HEAD -- main.go main_test.go\n")
		assert.Contains(t, sent, "Read each file fully:\n\n- tools/gen.py")
		assert.NotContains(t, sent, "+func Run() {}")
		assert.NotContains(t, sent, "+print(1)")
		assert.NotContains(t, sent, "vendor/lib/lib.go")
		assert.NotContains(t, sent, "go.lock")
		assert.Contains(t, sent, "- tools/gen.py")
	})

	t.Run("project skills replace the defaults", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		writeJSON(t, repository, ".agents/required-skills.json", map[string]any{
			"always": []string{"amoniac:testing", "golang-pro"},
			"files":  map[string][]string{"*.py": {"amoniac:helmcheck"}, "*.rb": {"amoniac:principles"}},
		})
		result, sent := s.start(t, repository, "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, sent, loadLinePrefix+"amoniac:testing, golang-pro, amoniac:helmcheck"+loadLineSuffix)
		assert.NotContains(t, sent, `<rules name="amoniac:`)
	})

	t.Run("keeps the order of the file globs of the project", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		writeFile(t, repository, ".agents/required-skills.json", `{"always": [], "files": {"*.py": ["z-skill"], "*.go": ["a-skill"]}}`)
		result, sent := s.start(t, repository, "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, sent, loadLinePrefix+"z-skill, a-skill"+loadLineSuffix)
	})

	t.Run("fails loudly on a broken config", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		writeFile(t, repository, ".agents/review.json", "{broken")
		result, _ := s.start(t, repository, "diff")
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "review.json is not valid JSON")
	})

	t.Run("fails loudly on an unreadable config", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		path := writeFile(t, repository, ".agents/review.json", "{}")
		require.NoError(t, os.Chmod(path, 0))
		t.Cleanup(func() { os.Chmod(path, 0o644) })
		result, _ := s.start(t, repository, "diff")
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "cannot read")
		assert.Contains(t, result.stderr, "review.json")
	})

	for _, tt := range []struct {
		name    string
		path    string
		config  string
		pattern string
	}{
		{"exclude", ".agents/review.json", `{"exclude": ["[z-a]"]}`, "[z-a]"},
		{"file glob", ".agents/required-skills.json", `{"always": [], "files": {"[z-a].go": ["a-skill"]}}`, "[z-a].go"},
	} {
		t.Run("fails loudly on an invalid "+tt.name+" pattern", func(t *testing.T) {
			s := newReviewSetup(t)
			repository := newPromptRepository(t)
			writeFile(t, repository, tt.path, tt.config)
			result := s.run(t, repository, s.env, "", "prompt", "diff")
			assert.Equal(t, 2, result.code)
			assert.True(t, strings.HasPrefix(result.stderr, "debate: "+filepath.Join(repository, tt.path)+` has an invalid pattern "`+tt.pattern+`"`), result.stderr)
			assert.NotContains(t, result.stderr, "panic")
		})
	}

	t.Run("a rename into an excluded folder keeps the old path", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newRepository(t, false)
		writeFile(t, repository, "src/a.go", "package src\n")
		runGit(t, repository, "add", ".")
		runGit(t, repository, "commit", "-q", "-m", "add a.go")
		runGit(t, repository, "mv", "src", "vendor")
		result := s.run(t, repository, s.env, "", "prompt", "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, result.stdout, "git diff HEAD -- src/a.go\n")
		assert.NotContains(t, result.stdout, "vendor/a.go")
	})

	t.Run("config exclude replaces the default", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		writeJSON(t, repository, ".agents/review.json", map[string]any{"exclude": []string{"tools/*"}})
		result, sent := s.start(t, repository, "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.NotContains(t, sent, "tools/gen.py")
		assert.Contains(t, sent, "go.lock")
	})

	t.Run("prompt diff prints the text of start without herdr", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		_, sent := s.start(t, repository, "diff")
		result := s.run(t, repository, s.env, "", "prompt", "diff")
		assert.Equal(t, 0, result.code)
		assert.Equal(t, sent+"\n", result.stdout)
	})

	t.Run("prompt diff exits 1 on a clean tree", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, false), s.env, "", "prompt", "diff")
		assert.Equal(t, 1, result.code)
		assert.Equal(t, "No changes to review.\n", result.stdout)
		assert.Empty(t, result.stderr)
	})

	t.Run("quotes non-ascii names in the git diff command only", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newRepository(t, false)
		runGit(t, repository, "config", "core.quotePath", "true")
		writeFile(t, repository, "конфіг.txt", "a\n")
		runGit(t, repository, "add", ".")
		runGit(t, repository, "commit", "-q", "-m", "add config")
		writeFile(t, repository, "конфіг.txt", "a\nb\n")
		writeFile(t, repository, "тест.py", "print(2)\n")
		result, sent := s.start(t, repository, "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, sent, "git diff HEAD -- 'конфіг.txt'\n")
		assert.Contains(t, sent, "- конфіг.txt")
		assert.Contains(t, sent, "- тест.py")
	})

	t.Run("does not quote letters, digits and safe signs", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newRepository(t, false)
		writeFile(t, repository, "azAZ09_@%+=:,.-/a.txt", "a\n")
		runGit(t, repository, "add", ".")
		runGit(t, repository, "commit", "-q", "-m", "add file")
		writeFile(t, repository, "azAZ09_@%+=:,.-/a.txt", "b\n")
		result := s.run(t, repository, s.env, "", "prompt", "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, result.stdout, "git diff HEAD -- azAZ09_@%+=:,.-/a.txt\n")
	})

	t.Run("prints none for the diff command when all changed files are new", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newRepository(t, false)
		writeFile(t, repository, "new.go", "package main\n")
		result := s.run(t, repository, s.env, "", "prompt", "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, result.stdout, "```bash\nnone\n```")
		assert.Contains(t, result.stdout, "Read each file fully:\n\n- new.go")
	})

	t.Run("prints none for the new files when no file is new", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newRepository(t, true), s.env, "", "prompt", "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, result.stdout, "```bash\ngit diff HEAD -- main.go\n```")
		assert.Contains(t, result.stdout, "Read each file fully:\n\nnone")
	})

	t.Run("reads the config and the new files from the root in a subdirectory", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		writeJSON(t, repository, ".agents/review.json", map[string]any{"exclude": []string{"main_test.go"}})
		result := s.run(t, filepath.Join(repository, "tools"), s.env, "", "prompt", "diff")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, result.stdout, "git diff HEAD -- main.go\n")
		assert.Contains(t, result.stdout, "- tools/gen.py")
	})

	t.Run("outside a repository names the config by its full path", func(t *testing.T) {
		s := newReviewSetup(t)
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		writeFile(t, dir, ".agents/review.json", "{broken")
		result := s.run(t, dir, s.env, "", "prompt", "diff")
		assert.Equal(t, 2, result.code)
		assert.True(t, strings.HasPrefix(result.stderr, "debate: "+filepath.Join(dir, ".agents/review.json")+" is not valid JSON"), result.stderr)
	})

	t.Run("outside a repository shows the error of git", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, t.TempDir(), s.env, "", "prompt", "diff")
		assert.Equal(t, 2, result.code)
		assert.True(t, strings.HasPrefix(result.stderr, "debate: git diff --name-only --no-renames -z HEAD failed: warning: Not a git repository."), result.stderr)
	})

	for _, tt := range []struct {
		name   string
		config string
		want   string
	}{
		{"null file globs keep the always skills", `{"always": ["only-skill"], "files": null}`, loadLinePrefix + "only-skill" + loadLineSuffix},
		{"no skills give no load line", `{"always": [], "files": {}}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newReviewSetup(t)
			repository := newPromptRepository(t)
			writeFile(t, repository, ".agents/required-skills.json", tt.config)
			result := s.run(t, repository, s.env, "", "prompt", "diff")
			require.Equal(t, 0, result.code, result.stderr)
			if tt.want == "" {
				assert.NotContains(t, result.stdout, loadLinePrefix)
				return
			}
			assert.Contains(t, result.stdout, tt.want)
		})
	}

	t.Run("fails loudly when the file globs are not an object", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPromptRepository(t)
		writeFile(t, repository, ".agents/required-skills.json", `{"always": [], "files": []}`)
		result := s.run(t, repository, s.env, "", "prompt", "diff")
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, `"files" must be a JSON object`)
	})

	for _, tt := range []struct {
		name     string
		pattern  string
		excluded []string
		kept     []string
	}{
		{"a negated set", "x[!a].go", []string{"xb.go", "x!.go"}, []string{"xa.go"}},
		{"a set with a space first", "x[ a].go", []string{"xa.go"}, []string{"xb.go"}},
		{"a set with a space and ] after it", "x[ ]a]", []string{"x a]"}, []string{"x]"}},
		{"a set with ] after its first sign", "x[a]]", []string{"xa]"}, []string{"x]"}},
		{"a set with ! after the first sign", "x[a!].go", []string{"xa.go", "x!.go"}, []string{"xb.go"}},
		{"a set with ] first", "x[]a].go", []string{"x].go", "xa.go"}, []string{"xb.go"}},
		{"a negated set with ] first", "x[!]a].go", []string{"xb.go"}, []string{"x].go", "xa.go"}},
		{"an open set", "x[a.go", []string{"x[a.go"}, []string{"xa.go"}},
		{"an open set with ] first", "x[]", []string{"x[]"}, []string{"x]"}},
		{"a [ at the end", "x[", []string{"x["}, []string{"xa.go"}},
	} {
		t.Run("excludes by "+tt.name, func(t *testing.T) {
			s := newReviewSetup(t)
			repository := newRepository(t, false)
			for _, file := range append(slices.Clone(tt.excluded), tt.kept...) {
				writeFile(t, repository, file, "x\n")
			}
			writeJSON(t, repository, ".agents/review.json", map[string]any{"exclude": []string{tt.pattern}})
			result := s.run(t, repository, s.env, "", "prompt", "diff")
			require.Equal(t, 0, result.code, result.stderr)
			listed := map[string]bool{}
			for _, line := range strings.Split(result.stdout, "\n") {
				if file, ok := strings.CutPrefix(line, "- "); ok {
					listed[file] = true
				}
			}
			for _, file := range tt.excluded {
				assert.False(t, listed[file], file)
			}
			for _, file := range tt.kept {
				assert.True(t, listed[file], file)
			}
		})
	}
}

func TestReviewPromptPlan(t *testing.T) {
	newPlanRepository := func(t *testing.T) string {
		repository := newPromptRepository(t)
		writeFile(t, repository, "docs/plans/2026-11-10-retry.md", "# Retry\n\n**Skills:** `amoniac:helmcheck`, `golang-pro`\n\n## Intent\n\nRetry the sync.\n")
		return repository
	}

	t.Run("checklist, plan text and one load line", func(t *testing.T) {
		s := newReviewSetup(t)
		result, sent := s.start(t, newPlanRepository(t), "plan", "docs/plans/2026-11-10-retry.md")
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, sent, "Does the Definition of Done prove the intent?")
		assert.Contains(t, sent, "Retry the sync.")
		assert.Contains(t, sent, loadLinePrefix+"amoniac:principles, amoniac:naming, amoniac:helmcheck, golang-pro"+loadLineSuffix)
		assert.NotContains(t, sent, "<rules")
		assert.NotContains(t, sent, "You do not need to load them")
		assert.NotContains(t, sent, "<diff>")
		assert.Contains(t, sent, "Plan file: docs/plans/2026-11-10-retry.md")
	})

	t.Run("prompt plan prints the text of start without herdr and runs no tool", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPlanRepository(t)
		_, sent := s.start(t, repository, "plan", "docs/plans/2026-11-10-retry.md")
		require.NoError(t, os.Remove(filepath.Join(s.fake, "calls.jsonl")))
		result := s.run(t, repository, s.env, "", "prompt", "plan", "docs/plans/2026-11-10-retry.md")
		assert.Equal(t, 0, result.code, result.stderr)
		assert.Equal(t, sent+"\n", result.stdout)
		assert.Nil(t, s.calls(t))
	})

	t.Run("prompt plan reads a plan by its absolute path", func(t *testing.T) {
		s := newReviewSetup(t)
		repository := newPlanRepository(t)
		plan := filepath.Join(repository, "docs/plans/2026-11-10-retry.md")
		result := s.run(t, repository, s.env, "", "prompt", "plan", plan)
		require.Equal(t, 0, result.code, result.stderr)
		assert.Contains(t, result.stdout, "Retry the sync.")
		assert.Contains(t, result.stdout, "Plan file: "+plan)
	})

	t.Run("prompt without a subject is a usage error", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newPlanRepository(t), s.env, "", "prompt")
		assert.Equal(t, 2, result.code)
		assert.True(t, strings.HasPrefix(result.stderr, "debate: accepts between 1 and 2 arg(s)"), result.stderr)
	})

	t.Run("prompt plan without a file is a usage error", func(t *testing.T) {
		s := newReviewSetup(t)
		result := s.run(t, newPlanRepository(t), s.env, "", "prompt", "plan")
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "plan needs the path")
	})
}
