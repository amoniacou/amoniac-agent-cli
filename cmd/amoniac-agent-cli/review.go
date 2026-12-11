package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	promptName     = "review-prompt.md"
	codexRule      = `prefix_rule(pattern=["hc", "send"], decision="allow")`
	hcNotFound     = 3
	muxMissing     = 3
	paneTimeout    = 10 * time.Second
	paneRetryDelay = 500 * time.Millisecond
)

var (
	agents     = []string{"claude", "codex"}
	paneLabels = []string{"herdr.space", "herdr.tab"}
)

//go:embed assets
var assets embed.FS

type hcTerminal struct {
	Address string            `json:"address"`
	State   string            `json:"state"`
	Parent  string            `json:"parent"`
	Labels  map[string]string `json:"labels"`
}

type toolResult struct {
	code   int
	stdout string
	stderr string
}

func newReviewCommand(cfg config) *cobra.Command {
	review := &cobra.Command{
		Use:         "review",
		Short:       "Run the review debate of /amoniac:review in herdr",
		Args:        cobra.NoArgs,
		RunE:        requireSubcommand,
		Annotations: map[string]string{errorPrefixKey: "debate"},
	}
	review.AddCommand(
		&cobra.Command{
			Use:   "env",
			Short: "Print herdr when this terminal runs in herdr, else none",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				fmt.Fprintln(cmd.OutOrStdout(), detectMux(cfg))
				return nil
			},
		},
		&cobra.Command{
			Use:   "codex-rules",
			Short: "Print the codex rule lines that let the reviewer run hc send outside its sandbox",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return printCodexRules(cmd.OutOrStdout(), cfg)
			},
		},
		&cobra.Command{
			Use:   "start [diff | plan PLAN_FILE] AGENT",
			Short: "Start a review debate with one reviewer in herdr",
			RunE: func(cmd *cobra.Command, args []string) error {
				return startDebate(cmd.OutOrStdout(), cmd.ErrOrStderr(), cfg, args)
			},
		},
		&cobra.Command{
			Use:   "prompt diff | prompt plan PLAN_FILE",
			Short: "Print the review prompt and start no reviewer",
			Args:  cobra.RangeArgs(1, 2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return printPrompt(cmd.OutOrStdout(), args)
			},
		},
		&cobra.Command{
			Use:   "ask REVIEWER DIRECTORY ROUND",
			Short: "Send a question to the reviewer with the reply instructions of the round; rounds after 1 read the question from stdin",
			Args:  cobra.ExactArgs(3),
			RunE: func(cmd *cobra.Command, args []string) error {
				return askReviewer(cmd.InOrStdin(), cmd.OutOrStdout(), cfg, args)
			},
		},
		&cobra.Command{
			Use:   "answer DIRECTORY ROUND",
			Short: "Print the answer file of a round; exit 1 when the reviewer did not write it yet",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return printAnswer(cmd.OutOrStdout(), args)
			},
		},
		&cobra.Command{
			Use:   "close REVIEWER",
			Short: "End a reviewer of this terminal and close its pane",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return closeReviewer(cmd.OutOrStdout(), cfg, args[0])
			},
		},
	)
	return review
}

func detectMux(cfg config) string {
	if cfg.terminalID != "" {
		return "herdr"
	}
	return "none"
}

func printCodexRules(out io.Writer, cfg config) error {
	if detectMux(cfg) == "none" {
		return &exitError{code: muxMissing, message: "herdr is necessary for a debate"}
	}
	path, err := exec.LookPath("hc")
	if err != nil {
		return errors.New("hc is not on PATH")
	}
	fmt.Fprintf(out, "host_executable(name=\"hc\", paths=[\"%s\"])\n", path)
	fmt.Fprintln(out, codexRule)
	return nil
}

func parseSubject(args []string) (string, string, []string, error) {
	subject, rest := args[0], args[1:]
	switch subject {
	case "diff":
		return subject, "", rest, nil
	case "plan":
		if len(rest) == 0 {
			return "", "", nil, errors.New("plan needs the path of the plan file")
		}
		return subject, rest[0], rest[1:], nil
	}
	return "", "", nil, fmt.Errorf("unknown subject %q: use diff or plan", subject)
}

func parseStart(args []string) (string, string, string, error) {
	subject, planFile, names := "diff", "", args
	if len(args) > 0 && !slices.Contains(agents, args[0]) {
		var err error
		subject, planFile, names, err = parseSubject(args)
		if err != nil {
			return "", "", "", err
		}
	}
	var selected []string
	for _, item := range names {
		for _, name := range strings.Split(item, ",") {
			if name = strings.TrimSpace(name); name != "" {
				selected = append(selected, name)
			}
		}
	}
	selected = unique(selected)
	if len(selected) != 1 || !slices.Contains(agents, selected[0]) {
		shown := strings.Join(selected, ", ")
		if shown == "" {
			shown = "none"
		}
		return "", "", "", fmt.Errorf("the debate needs exactly one reviewer, claude or codex, not: %s", shown)
	}
	return subject, planFile, selected[0], nil
}

func startDebate(out, errOut io.Writer, cfg config, args []string) error {
	subject, planFile, agent, err := parseStart(args)
	if err != nil {
		return err
	}
	if detectMux(cfg) == "none" {
		return &exitError{code: muxMissing, message: "herdr is necessary for a debate"}
	}
	if agent == "codex" {
		if err := checkCodexRule(cfg); err != nil {
			return err
		}
	}
	if cfg.runtimeDir == "" {
		return errors.New("XDG_RUNTIME_DIR is not set")
	}

	root := findRepositoryRoot()
	prompt, err := buildPrompt(root, subject, planFile)
	if errors.Is(err, errNoChanges) {
		fmt.Fprintln(out, "No changes to review.")
		return &exitError{code: 1}
	}
	if err != nil {
		return err
	}

	authorDir := filepath.Join(cfg.runtimeDir, "amoniac", "reviews", cfg.terminalID)
	if err := os.MkdirAll(authorDir, 0o755); err != nil {
		return err
	}
	directory, err := os.MkdirTemp(authorDir, time.Now().Format("20060102-150405-")+"*")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, promptName), []byte(prompt), 0o644); err != nil {
		return err
	}

	reviewer, name, err := startReviewer(errOut, agent, cfg.terminalID, root, directory)
	if err != nil {
		return err
	}
	values := map[string]string{"reviewer": reviewer, "name": name, "author": cfg.terminalID, "directory": directory}
	values["wait"] = fillTemplate("debate-wait-herdr.md", values)
	fmt.Fprintln(out, fillTemplate("debate-author.md", values))
	return nil
}

func printPrompt(out io.Writer, args []string) error {
	subject, planFile, _, err := parseSubject(args)
	if err != nil {
		return err
	}
	prompt, err := buildPrompt(findRepositoryRoot(), subject, planFile)
	if errors.Is(err, errNoChanges) {
		fmt.Fprintln(out, "No changes to review.")
		return &exitError{code: 1}
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(out, prompt)
	return nil
}

func askReviewer(in io.Reader, out io.Writer, cfg config, args []string) error {
	reviewer, directory := args[0], args[1]
	round, err := parseRound(args[2])
	if err != nil {
		return err
	}
	if detectMux(cfg) == "none" {
		return errors.New("herdr is necessary for a debate")
	}
	question := ""
	if round > 1 {
		data, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		question = strings.TrimSpace(string(data))
		if question == "" {
			return errors.New("no question on stdin")
		}
	}
	command := []string{"hc", "send", reviewer, buildQuestion(cfg.terminalID, directory, round, question)}
	result, err := runTool(command)
	if err != nil {
		return err
	}
	if result.code != 0 {
		return describeFailure(command, result)
	}
	fmt.Fprintf(out, "Round %d sent to %s.\n", round, reviewer)
	return nil
}

func printAnswer(out io.Writer, args []string) error {
	round, err := parseRound(args[1])
	if err != nil {
		return err
	}
	path := filepath.Join(args[0], fmt.Sprintf("review-%d.md", round))
	data, err := os.ReadFile(path)
	if err != nil {
		return &exitError{code: 1, message: fmt.Sprintf("no answer file %s yet", path)}
	}
	fmt.Fprintln(out, string(data))
	return nil
}

func closeReviewer(out io.Writer, cfg config, reviewer string) error {
	if detectMux(cfg) == "none" {
		return errors.New("herdr is necessary for a debate")
	}
	command := []string{"hc", "get", reviewer, "--json"}
	result, err := runTool(command)
	if err != nil {
		return err
	}
	var terminal hcTerminal
	if result.code != 0 || json.Unmarshal([]byte(result.stdout), &terminal) != nil {
		return describeFailure(command, result)
	}
	if terminal.Parent != cfg.terminalID {
		return fmt.Errorf("%s is not a reviewer of this terminal", reviewer)
	}
	if terminal.State != "live" {
		fmt.Fprintf(out, "The reviewer %s is already closed.\n", reviewer)
		return nil
	}
	command = []string{"hc", "kill", reviewer}
	if result, err = runTool(command); err != nil {
		return err
	}
	if result.code != 0 {
		return describeFailure(command, result)
	}
	fmt.Fprintf(out, "Closed the reviewer %s.\n", reviewer)
	return nil
}

func parseRound(text string) (int, error) {
	round, err := strconv.Atoi(text)
	if err != nil || round < 1 {
		return 0, fmt.Errorf("the round must be a number of 1 or more, not %q", text)
	}
	return round, nil
}

func checkCodexRule(cfg config) error {
	path := filepath.Join(cfg.codexHome, "rules", "default.rules")
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == codexRule {
			return nil
		}
	}
	return fmt.Errorf("codex cannot reply from its sandbox: run /amoniac:setup-review first (%s has no hc rule)", path)
}

func startReviewer(errOut io.Writer, agent, author, root, directory string) (string, string, error) {
	name, err := findFreeName(fmt.Sprintf("review-%s-%s", agent, author))
	if err != nil {
		return "", "", err
	}
	labels, err := findPaneLabels(author)
	if err != nil {
		return "", "", err
	}
	question := fillTemplate("debate-reviewer.md", nil) + "\n\n" + buildQuestion(author, directory, 1, "")
	command := append([]string{"hc", "run", "--bg", "--json", "--name", name}, labels...)
	command = append(command, "--cwd", root, "--")
	command = append(command, agentCommand(agent, directory)...)
	command = append(command, question)
	result, err := runTool(command)
	if err != nil {
		return "", "", err
	}
	var started hcTerminal
	if err := json.Unmarshal([]byte(result.stdout), &started); err != nil || result.code != 0 || started.Address == "" {
		return "", "", describeFailure(command, result)
	}
	if len(labels) == 0 {
		shown, err := showHerdrPane(started.Address)
		if err != nil {
			return "", "", err
		}
		if shown.code != 0 {
			fmt.Fprintf(errOut, "debate: the reviewer runs, but herdr-app did not show its pane: %s\n", firstNonEmpty(shown.stdout, shown.stderr))
		}
	}
	return started.Address, name, nil
}

func agentCommand(agent, directory string) []string {
	if agent == "codex" {
		return []string{
			"codex", "--no-daemon",
			"-c", "approval_policy=never",
			"-c", `web_search="live"`,
			"-c", `default_permissions="amoniac-review"`,
			"-c", fmt.Sprintf(`permissions.amoniac-review={extends=":read-only", filesystem={%q="write"}, network={enabled=true}}`, directory),
		}
	}
	return []string{
		"claude", "--permission-mode", "dontAsk", "--allowedTools",
		"Read", "Glob", "Grep", "Skill", "Edit(/" + directory + "/**)", "Bash(hc send:*)", "Bash(git diff:*)", "Bash(git log:*)",
		"WebFetch", "WebSearch", "Bash(firecrawl scrape:*)", "Bash(firecrawl search:*)", "mcp__claude_ai_Firecrawl__*",
		"--",
	}
}

func findFreeName(base string) (string, error) {
	name := base
	for number := 1; ; {
		command := []string{"hc", "get", name, "--json"}
		result, err := runTool(command)
		if err != nil {
			return "", err
		}
		if result.code == hcNotFound {
			return name, nil
		}
		if result.code != 0 {
			return "", describeFailure(command, result)
		}
		var terminal hcTerminal
		if err := json.Unmarshal([]byte(result.stdout), &terminal); err != nil {
			return "", describeFailure(command, result)
		}
		if terminal.State != "live" {
			return name, nil
		}
		number++
		name = fmt.Sprintf("%s-%d", base, number)
	}
}

func findPaneLabels(author string) ([]string, error) {
	command := []string{"hc", "get", author, "--json"}
	result, err := runTool(command)
	if err != nil {
		return nil, err
	}
	var terminal hcTerminal
	if result.code != 0 || json.Unmarshal([]byte(result.stdout), &terminal) != nil {
		return nil, describeFailure(command, result)
	}
	if _, ok := terminal.Labels["herdr.space"]; !ok {
		return nil, nil
	}
	var options []string
	for _, key := range paneLabels {
		if value, ok := terminal.Labels[key]; ok {
			options = append(options, "--label", key+"="+value)
		}
	}
	return options, nil
}

func showHerdrPane(address string) (toolResult, error) {
	command := []string{"herdr-app", "do", "terminal.keep", "--terminal", address, "--place", "right"}
	deadline := time.Now().Add(paneTimeout)
	for {
		result, err := runTool(command)
		if err != nil || result.code == 0 || time.Now().After(deadline) {
			return result, err
		}
		time.Sleep(paneRetryDelay)
	}
}

func buildQuestion(author, directory string, round int, question string) string {
	reply := fillTemplate("debate-reply-herdr.md", map[string]string{"author": author, "directory": directory, "round": strconv.Itoa(round)})
	if round == 1 {
		question = fillTemplate("debate-round-1.md", map[string]string{"prompt_file": filepath.Join(directory, promptName)})
	}
	return question + " " + reply
}

func fillTemplate(name string, values map[string]string) string {
	pairs := make([]string, 0, 2*len(values))
	for key, value := range values {
		pairs = append(pairs, "{{"+key+"}}", value)
	}
	return strings.TrimSpace(strings.NewReplacer(pairs...).Replace(readAsset(name)))
}

func readAsset(name string) string {
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func runTool(command []string) (toolResult, error) {
	process := exec.Command(command[0], command[1:]...)
	var stdout, stderr bytes.Buffer
	process.Stdout = &stdout
	process.Stderr = &stderr
	err := process.Run()
	result := toolResult{stdout: stdout.String(), stderr: stderr.String()}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		result.code = exitErr.ExitCode()
	case errors.Is(err, exec.ErrNotFound):
		return result, fmt.Errorf("%s is not on PATH", command[0])
	default:
		return result, err
	}
	return result, nil
}

func describeFailure(command []string, result toolResult) error {
	return fmt.Errorf("%s failed (exit %d): %s", strings.Join(command[:2], " "), result.code, firstNonEmpty(result.stderr, result.stdout))
}

func firstNonEmpty(texts ...string) string {
	for _, text := range texts {
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
