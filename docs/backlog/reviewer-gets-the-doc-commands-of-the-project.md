---
worth: yes
where: cmd/amoniac-agent-cli/review.go:350
added: 2026-12-10
---
# the reviewer gets the documentation commands of the project

The claude reviewer runs in `dontAsk` mode. It can run only `hc send`, `git diff`, `git log` and `firecrawl`. Thus, it cannot read the documentation of a dependency with the tool of the project, for example `go doc`, `npm view` or `helm show`. The codex reviewer has no such limit. The claude reviewer of the diff review in December 2026 found this. Then the plan review prompt stopped telling the reviewer to use `go doc`.

Wanted:

- A built-in dictionary in the program. Each entry has marker files and read-only commands, for example `go.mod` → `go doc`, `package.json` → `npm view`, `Chart.yaml` → `helm show`.
- A global user config that adds or replaces entries.
- `review start` finds the markers in the repository, adds `Bash(<command>:*)` to the claude allow list, and names the commands in the prompt.

Open questions: the path of the global config; whether `.agents/review.json` of a project can add entries; whether the search for markers looks only in the root or in the whole tree (monorepo).
