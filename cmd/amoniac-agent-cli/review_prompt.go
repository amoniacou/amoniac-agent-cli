package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	reviewConfigFile   = ".agents/review.json"
	requiredSkillsFile = ".agents/required-skills.json"
)

var errNoChanges = errors.New("no changes to review")

var (
	defaultExclude = []string{"*.lock", "*.min.js", "vendor/**"}
	defaultAlways  = []string{"amoniac:principles", "amoniac:naming"}
	defaultFiles   = skillRules{
		{"*.go", []string{"amoniac:go-best-practices"}},
		{"*_test.go", []string{"amoniac:testing"}},
		{"*_spec.rb", []string{"amoniac:testing"}},
		{"*_test.rb", []string{"amoniac:testing"}},
		{"test_*.py", []string{"amoniac:testing"}},
		{"*_test.py", []string{"amoniac:testing"}},
		{"*.test.*", []string{"amoniac:testing"}},
		{"*.spec.*", []string{"amoniac:testing"}},
		{"spec/*", []string{"amoniac:testing"}},
		{"test/*", []string{"amoniac:testing"}},
		{"tests/*", []string{"amoniac:testing"}},
		{"Chart.yaml", []string{"amoniac:helmcheck"}},
		{"values*.yaml", []string{"amoniac:helmcheck"}},
		{"charts/*.yaml", []string{"amoniac:helmcheck"}},
		{"*/templates/*.yaml", []string{"amoniac:helmcheck"}},
		{"*/templates/*.tpl", []string{"amoniac:helmcheck"}},
	}
	languages = []struct {
		name     string
		patterns []string
	}{
		{"ruby", []string{"*.rb", "*.rake", "Gemfile"}},
		{"javascript", []string{"*.js", "*.mjs", "*.cjs", "*.jsx", "*.ts", "*.tsx", "*.vue"}},
		{"python", []string{"*.py"}},
		{"shell", []string{"*.sh", "*.bash", "*.zsh"}},
	}
	skillsLinePattern = regexp.MustCompile(`(?m)^\*\*Skills:\*\*(.*)$`)
	backtickPattern   = regexp.MustCompile("`([^`]+)`")
)

type skillRule struct {
	pattern string
	skills  []string
}

type skillRules []skillRule

func (r *skillRules) UnmarshalJSON(data []byte) error {
	*r = nil
	if string(bytes.TrimSpace(data)) == "null" {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	start, err := decoder.Token()
	if err != nil {
		return err
	}
	if delim, ok := start.(json.Delim); !ok || delim != '{' {
		return errors.New(`"files" must be a JSON object`)
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		var skills []string
		if err := decoder.Decode(&skills); err != nil {
			return err
		}
		*r = append(*r, skillRule{pattern: key.(string), skills: skills})
	}
	return nil
}

type requiredSkills struct {
	Always []string   `json:"always"`
	Files  skillRules `json:"files"`
}

type reviewConfig struct {
	Exclude *[]string `json:"exclude"`
}

func buildPrompt(root, subject, planFile string) (string, error) {
	if subject == "plan" {
		return buildPlanPrompt(root, planFile)
	}
	exclude, err := loadExclude(root)
	if err != nil {
		return "", err
	}
	return buildDiffPrompt(root, exclude)
}

func buildDiffPrompt(root string, exclude []string) (string, error) {
	tracked, err := listChangedFiles(root, exclude, "diff", "--name-only", "--no-renames", "-z", "HEAD")
	if err != nil {
		return "", err
	}
	untracked, err := listChangedFiles(root, exclude, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	files := unique(append(slices.Clone(tracked), untracked...))
	if len(files) == 0 {
		return "", errNoChanges
	}

	command := "none"
	if len(tracked) > 0 {
		quoted := make([]string, len(tracked))
		for i, file := range tracked {
			quoted[i] = shellQuote(file)
		}
		command = "git diff HEAD -- " + strings.Join(quoted, " ")
	}
	newFiles := "none"
	if len(untracked) > 0 {
		newFiles = bulletList(untracked)
	}
	var languageNames []string
	for _, language := range languages {
		if slices.ContainsFunc(files, func(file string) bool { return matchesAny(file, language.patterns) }) {
			languageNames = append(languageNames, language.name)
		}
	}
	skills, err := skillsForFiles(root, files)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer(
		"{{rules}}", buildRules(skills, languageNames),
		"{{files}}", bulletList(files),
		"{{diff_command}}", command,
		"{{new_files}}", newFiles,
	).Replace(readAsset("diff-review.md")), nil
}

func buildPlanPrompt(root, planFile string) (string, error) {
	planPath := planFile
	if !filepath.IsAbs(planPath) {
		planPath = filepath.Join(root, planFile)
	}
	data, err := os.ReadFile(planPath)
	if err != nil {
		return "", fmt.Errorf("cannot read plan file %s: %w", planFile, pathErrorCause(err))
	}
	planText := string(data)
	skills, err := skillsForPlan(root, planText)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{
		strings.TrimSpace(readAsset("plan-review.md")),
		buildRules(skills, nil),
		"Plan file: " + planFile,
		"<plan>\n" + strings.TrimSpace(planText) + "\n</plan>",
	}, "\n\n"), nil
}

func buildRules(skills, languageNames []string) string {
	var blocks []string
	for _, name := range languageNames {
		blocks = append(blocks, fmt.Sprintf("<rules name=%q>\n%s\n</rules>", name, strings.TrimSpace(readAsset("languages/"+name+".md"))))
	}
	if len(skills) > 0 {
		blocks = append(blocks, "Load these skills before you read the code, and apply them: "+strings.Join(skills, ", ")+". Without a Skill tool, read the SKILL.md of each skill.")
	}
	return strings.Join(blocks, "\n\n")
}

func skillsForFiles(root string, files []string) ([]string, error) {
	always, rules, err := loadSkillRules(root)
	if err != nil {
		return nil, err
	}
	skills := slices.Clone(always)
	for _, rule := range rules {
		if slices.ContainsFunc(files, func(file string) bool { return matches(file, rule.pattern) }) {
			skills = append(skills, rule.skills...)
		}
	}
	return unique(skills), nil
}

func skillsForPlan(root, planText string) ([]string, error) {
	always, _, err := loadSkillRules(root)
	if err != nil {
		return nil, err
	}
	skills := append(slices.Clone(always), defaultAlways...)
	if line := skillsLinePattern.FindStringSubmatch(planText); line != nil {
		for _, named := range backtickPattern.FindAllStringSubmatch(line[1], -1) {
			skills = append(skills, named[1])
		}
	}
	return unique(skills), nil
}

func loadSkillRules(root string) ([]string, skillRules, error) {
	var loaded requiredSkills
	path := filepath.Join(root, requiredSkillsFile)
	found, err := readJSONObject(path, &loaded)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return defaultAlways, defaultFiles, nil
	}
	for _, rule := range loaded.Files {
		if err := validatePattern(path, rule.pattern); err != nil {
			return nil, nil, err
		}
	}
	return loaded.Always, loaded.Files, nil
}

func loadExclude(root string) ([]string, error) {
	var loaded reviewConfig
	path := filepath.Join(root, reviewConfigFile)
	if _, err := readJSONObject(path, &loaded); err != nil {
		return nil, err
	}
	if loaded.Exclude == nil {
		return defaultExclude, nil
	}
	for _, pattern := range *loaded.Exclude {
		if err := validatePattern(path, pattern); err != nil {
			return nil, err
		}
	}
	return *loaded.Exclude, nil
}

func validatePattern(path, pattern string) error {
	if _, err := regexp.Compile(translateGlob(pattern)); err != nil {
		return fmt.Errorf("%s has an invalid pattern %q: %w", path, pattern, err)
	}
	return nil
}

func readJSONObject(path string, target any) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot read %s: %w", path, pathErrorCause(err))
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return false, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if _, ok := value.(map[string]any); !ok {
		return false, fmt.Errorf("%s must hold a JSON object", path)
	}
	if err := json.Unmarshal(data, target); err != nil {
		return false, fmt.Errorf("%s has a value of a wrong type: %w", path, err)
	}
	return true, nil
}

func listChangedFiles(root string, exclude []string, args ...string) ([]string, error) {
	output, err := runGit(root, args...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, file := range strings.Split(output, "\x00") {
		if file != "" && !matchesAny(file, exclude) {
			files = append(files, file)
		}
	}
	return files, nil
}

func runGit(root string, args ...string) (string, error) {
	command := exec.Command("git", args...)
	command.Dir = root
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		reason := strings.TrimSpace(stderr.String())
		if reason == "" {
			reason = err.Error()
		}
		return "", fmt.Errorf("git %s failed: %s", strings.Join(args, " "), reason)
	}
	return stdout.String(), nil
}

func findRepositoryRoot() string {
	output, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err == nil {
		return strings.TrimSpace(string(output))
	}
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

func matchesAny(file string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool { return matches(file, pattern) })
}

func matches(file, pattern string) bool {
	return fnmatch(file, pattern) || fnmatch(path.Base(file), pattern)
}

func fnmatch(name, pattern string) bool {
	return regexp.MustCompile(translateGlob(pattern)).MatchString(name)
}

func translateGlob(pattern string) string {
	var expression strings.Builder
	expression.WriteString(`(?s)\A`)
	runes := []rune(pattern)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '*':
			expression.WriteString(".*")
		case '?':
			expression.WriteString(".")
		case '[':
			end := i + 1
			if end < len(runes) && runes[end] == '!' {
				end++
			}
			if end < len(runes) && runes[end] == ']' {
				end++
			}
			for end < len(runes) && runes[end] != ']' {
				end++
			}
			if end >= len(runes) {
				expression.WriteString(`\[`)
				continue
			}
			set := runes[i+1 : end]
			expression.WriteString("[")
			if len(set) > 0 && set[0] == '!' {
				expression.WriteString("^")
				set = set[1:]
			}
			for _, r := range set {
				if strings.ContainsRune(`\[]^`, r) {
					expression.WriteRune('\\')
				}
				expression.WriteRune(r)
			}
			expression.WriteString("]")
			i = end
		default:
			expression.WriteString(regexp.QuoteMeta(string(runes[i])))
		}
	}
	expression.WriteString(`\z`)
	return expression.String()
}

func unique(items []string) []string {
	var result []string
	for _, item := range items {
		if !slices.Contains(result, item) {
			result = append(result, item)
		}
	}
	return result
}

func bulletList(items []string) string {
	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = "- " + item
	}
	return strings.Join(lines, "\n")
}
