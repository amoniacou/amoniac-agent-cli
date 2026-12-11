package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

var (
	titlePattern   = regexp.MustCompile(`(?m)^# .+$`)
	goalPattern    = regexp.MustCompile(`(?m)^\*\*Goal:\*\*.*$`)
	sectionPattern = regexp.MustCompile(`(?m)^## (.+)$`)
	openBoxPattern = regexp.MustCompile(`(?m)^\s*- (?:\S+ )?\[ \] .*$`)
	statusPattern  = regexp.MustCompile(`^\*\*Status:\*\*\s*(.+?)\s*$`)
)

func newPlanCommand() *cobra.Command {
	plan := &cobra.Command{
		Use:         "plan",
		Short:       "Commands for plans in docs/plans/",
		Args:        cobra.NoArgs,
		RunE:        requireSubcommand,
		Annotations: map[string]string{errorPrefixKey: "complete_plan"},
	}
	var force bool
	complete := &cobra.Command{
		Use:   "complete PLAN_FILE",
		Short: "Keep the title, Goal and Decisions of a finished plan in docs/plans/completed/",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return completePlan(cmd.OutOrStdout(), args[0], force)
		},
	}
	complete.Flags().BoolVar(&force, "force", false, "complete the plan also with open boxes")
	plan.AddCommand(complete)
	return plan
}

func completePlan(out io.Writer, path string, force bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", path, pathErrorCause(err))
	}
	text := string(data)
	if items := findOpenItems(text); len(items) > 0 && !force {
		fmt.Fprintln(out, "The plan has open boxes or iterations that are not done. Close them, or run again with --force:")
		fmt.Fprintln(out, strings.Join(items, "\n"))
		return &exitError{code: 1}
	}
	completed, err := buildCompletedText(text, path)
	if err != nil {
		return err
	}
	target := filepath.Join(filepath.Dir(path), "completed", filepath.Base(path))
	if _, err := os.Stat(target); err == nil {
		return fmt.Errorf("%s already exists", target)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, []byte(completed), 0o644); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	fmt.Fprintf(out, "Completed plan: %s\n", target)
	fmt.Fprintf(out, "Deleted plan: %s\n", path)
	return nil
}

func findOpenItems(text string) []string {
	var items []string
	for _, box := range openBoxPattern.FindAllString(text, -1) {
		items = append(items, strings.TrimSpace(box))
	}
	return append(items, findOpenIterations(text)...)
}

func findOpenIterations(text string) []string {
	lines := strings.Split(text, "\n")
	var items []string
	for i := 0; i < len(lines); i++ {
		name, ok := strings.CutPrefix(lines[i], "### ")
		if !ok || name == "" {
			continue
		}
		for j := i + 1; j < len(lines) && !strings.HasPrefix(lines[j], "### "); j++ {
			status := statusPattern.FindStringSubmatch(lines[j])
			if status == nil {
				continue
			}
			if status[1] != "done" {
				items = append(items, name+": "+status[1])
			}
			i = j
			break
		}
	}
	return items
}

func findDecisionSections(text string) []string {
	headings := sectionPattern.FindAllStringSubmatchIndex(text, -1)
	var sections []string
	for index, heading := range headings {
		if !strings.Contains(strings.ToLower(text[heading[2]:heading[3]]), "decision") {
			continue
		}
		end := len(text)
		if index+1 < len(headings) {
			end = headings[index+1][0]
		}
		sections = append(sections, strings.TrimSpace(text[heading[0]:end]))
	}
	return sections
}

func buildCompletedText(text, path string) (string, error) {
	title := titlePattern.FindString(text)
	if title == "" {
		return "", fmt.Errorf("%s has no title line", path)
	}
	sections := findDecisionSections(text)
	if len(sections) == 0 {
		return "", fmt.Errorf("%s has no Decisions section", path)
	}
	parts := []string{title}
	if goal := goalPattern.FindString(text); goal != "" {
		parts = append(parts, goal)
	}
	return strings.Join(append(parts, sections...), "\n\n") + "\n", nil
}
