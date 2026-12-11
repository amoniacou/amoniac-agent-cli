package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func completePlan(t *testing.T, args ...string) commandResult {
	t.Helper()
	return runBinary(t, binary, t.TempDir(), os.Environ(), "", append([]string{"plan", "complete"}, args...)...)
}

func TestPlanComplete(t *testing.T) {
	planText := readFile(t, "testdata/plan.md")
	wbsText := readFile(t, "testdata/wbs.md")
	newPlans := func(t *testing.T) string {
		return filepath.Join(t.TempDir(), "docs", "plans")
	}

	t.Run("keeps the title, goal and decisions of a done plan", func(t *testing.T) {
		plans := newPlans(t)
		plan := writeFile(t, plans, "2026-11-10-retry.md", planText)
		completed := filepath.Join(plans, "completed", "2026-11-10-retry.md")

		result := completePlan(t, plan)
		require.Equal(t, 0, result.code, result.stderr)
		kept := readFile(t, completed)
		assert.Contains(t, kept, "# Retry the sync")
		assert.Contains(t, kept, "**Goal:** Retry a failed sync one time.")
		assert.Contains(t, kept, "- **No backoff state**")
		for _, dropped := range []string{"Intent", "Traps", "Definition of Done", "Wrap-up", "Kind of change"} {
			assert.NotContains(t, kept, dropped)
		}
		assert.NoFileExists(t, plan)
		assert.Equal(t, "Completed plan: "+completed+"\nDeleted plan: "+plan+"\n", result.stdout)

		writeFile(t, plans, "2026-11-10-retry.md", planText)
		result = completePlan(t, plan)
		assert.Equal(t, planText, readFile(t, plan))
		assert.Equal(t, 2, result.code)
		assert.Equal(t, kept, readFile(t, completed))
		assert.True(t, strings.HasPrefix(result.stderr, "complete_plan: "), result.stderr)
		assert.Contains(t, result.stderr, "already exists")
	})

	t.Run("refuses a plan with an open box unless --force", func(t *testing.T) {
		plans := newPlans(t)
		plan := writeFile(t, plans, "2026-11-11-open.md", strings.Replace(planText, "- [x] A failed sync", "- [ ] A failed sync", 1))
		completed := filepath.Join(plans, "completed", "2026-11-11-open.md")

		result := completePlan(t, plan)
		assert.Equal(t, 1, result.code)
		assert.NoFileExists(t, completed)
		assert.Contains(t, result.stdout, "- [ ] A failed sync runs again")

		result = completePlan(t, plan, "--force")
		assert.Equal(t, 0, result.code, result.stderr)
		assert.FileExists(t, completed)
	})

	t.Run("refuses a plan with an open added box", func(t *testing.T) {
		plans := newPlans(t)
		plan := writeFile(t, plans, "2026-11-11-added.md", planText+"\n- ➕ [ ] Retry the webhook too\n")
		result := completePlan(t, plan)
		assert.Equal(t, 1, result.code)
		assert.NoFileExists(t, filepath.Join(plans, "completed", "2026-11-11-added.md"))
		assert.Contains(t, result.stdout, "- ➕ [ ] Retry the webhook too")
	})

	t.Run("keeps the title and the grouping decision of a wbs", func(t *testing.T) {
		plans := newPlans(t)
		wbs := writeFile(t, plans, "wbs-billing.md", wbsText)
		result := completePlan(t, wbs)
		require.Equal(t, 0, result.code, result.stderr)
		kept := readFile(t, filepath.Join(plans, "completed", "wbs-billing.md"))
		assert.Contains(t, kept, "# WBS: Billing epic")
		assert.Contains(t, kept, "Group by service")
		for _, dropped := range []string{"Scope", "Iterations", "Progress log"} {
			assert.NotContains(t, kept, dropped)
		}
	})

	t.Run("refuses a wbs with an iteration that is not done", func(t *testing.T) {
		plans := newPlans(t)
		wbs := writeFile(t, plans, "wbs-open.md", strings.Replace(wbsText,
			"**Status:** done\n**Group reason:** no group — independent\n**INVEST notes:** none\n\n## Progress",
			"**Status:** not started\n**Group reason:** no group — independent\n**INVEST notes:** none\n\n## Progress", 1))
		result := completePlan(t, wbs)
		assert.Equal(t, 1, result.code)
		assert.NoFileExists(t, filepath.Join(plans, "completed", "wbs-open.md"))
		assert.Contains(t, result.stdout, "Iteration 2: payments: not started")
	})

	t.Run("fails loudly without a decisions section", func(t *testing.T) {
		plans := newPlans(t)
		plan := writeFile(t, plans, "2026-11-12-empty.md", strings.SplitN(planText, "\n\n", 2)[0]+"\n")
		result := completePlan(t, plan)
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "complete_plan: ")
		assert.Contains(t, result.stderr, "no Decisions section")
	})

	t.Run("fails loudly on a missing plan", func(t *testing.T) {
		result := completePlan(t, filepath.Join(newPlans(t), "missing.md"))
		assert.Equal(t, 2, result.code)
		assert.True(t, strings.HasPrefix(result.stderr, "complete_plan: cannot read"), result.stderr)
	})

	t.Run("deletes a tracked plan only in the work tree", func(t *testing.T) {
		repository := t.TempDir()
		tracked := writeFile(t, repository, "docs/plans/2026-11-13-tracked.md", planText)
		runGit(t, repository, "init", "-q")
		runGit(t, repository, "add", ".")
		runGit(t, repository, "commit", "-q", "-m", "plan")
		result := completePlan(t, tracked)
		assert.Equal(t, 0, result.code, result.stderr)
		assert.NoFileExists(t, tracked)
		status := exec.Command("git", "status", "--porcelain")
		status.Dir = repository
		output, err := status.Output()
		require.NoError(t, err)
		assert.Equal(t, " D docs/plans/2026-11-13-tracked.md\n?? docs/plans/completed/\n", string(output))
	})

	t.Run("lists each open box", func(t *testing.T) {
		plan := writeFile(t, newPlans(t), "2026-11-14-boxes.md", planText+"\n- [ ] One\n- [ ] Two\n- [ ] Three\n")
		result := completePlan(t, plan)
		assert.Equal(t, 1, result.code)
		assert.Contains(t, result.stdout, "- [ ] One\n- [ ] Two\n- [ ] Three\n")
	})

	t.Run("lists only the iterations whose own status is not done", func(t *testing.T) {
		text := "# WBS: X\n**Status:** draft\n\n## Grouping decision\n\nKeep.\n\n## Iterations\n\n" +
			"### \n**Status:** open\n\n" +
			"### Iteration 1: a\n\n" +
			"### Iteration 2: b\n**Status:** blocked\n\n" +
			"### Iteration 3: c\n**Status:** done\n"
		result := completePlan(t, writeFile(t, newPlans(t), "wbs-x.md", text))
		assert.Equal(t, 1, result.code)
		assert.Equal(t, "The plan has open boxes or iterations that are not done. Close them, or run again with --force:\nIteration 2: b: blocked\n", result.stdout)
	})

	t.Run("lists an iteration on the first line", func(t *testing.T) {
		result := completePlan(t, writeFile(t, newPlans(t), "wbs-first.md", "### Iteration 1: a\n**Status:** open\n"))
		assert.Equal(t, 1, result.code)
		assert.Contains(t, result.stdout, "Iteration 1: a: open")
	})

	t.Run("completes a plan whose last iteration has no status", func(t *testing.T) {
		result := completePlan(t, writeFile(t, newPlans(t), "wbs-last.md", "# T\n\n## Decisions\n\n- d\n\n### Iteration 1: a\n"))
		assert.Equal(t, 0, result.code, result.stderr)
	})

	t.Run("keeps a last Decisions section with its heading and no goal", func(t *testing.T) {
		plans := newPlans(t)
		plan := writeFile(t, plans, "2026-11-15-last.md", "# T\n\nIntro.\n\n## Intent\n\nI.\n\n## Decisions\n\n- d\n")
		result := completePlan(t, plan)
		require.Equal(t, 0, result.code, result.stderr)
		assert.Equal(t, "# T\n\n## Decisions\n\n- d\n", readFile(t, filepath.Join(plans, "completed", "2026-11-15-last.md")))
	})

	t.Run("fails loudly without a title", func(t *testing.T) {
		result := completePlan(t, writeFile(t, newPlans(t), "2026-11-16-untitled.md", "## Decisions\n\n- d\n"))
		assert.Equal(t, 2, result.code)
		assert.Contains(t, result.stderr, "has no title line")
	})

	t.Run("a missing file argument is a usage error", func(t *testing.T) {
		result := completePlan(t)
		assert.Equal(t, 2, result.code)
		assert.True(t, strings.HasPrefix(result.stderr, "complete_plan: "), result.stderr)
	})
}
