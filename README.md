# amoniac-agent-cli

The command line program of the [amoniac agent skills](https://github.com/amoniacou/agent-skills) plugin. The skills `/amoniac:review`, `/amoniac:setup-review` and `/amoniac:complete-plan` run it.

## Install

Download the archive for your system from [Releases](https://github.com/amoniacou/amoniac-agent-cli/releases) and put `amoniac-agent-cli` in a directory on your `PATH`. For example, on Linux with an x86-64 processor:

```sh
gh release download --repo amoniacou/amoniac-agent-cli --pattern '*_linux_amd64.tar.gz' --output - | tar -xz -C ~/.local/bin amoniac-agent-cli
amoniac-agent-cli version
```

The archives are `amoniac-agent-cli_<version>_<os>_<arch>.tar.gz` for `linux` and `darwin`, `amd64` and `arm64`.

At session start, the plugin runs `amoniac-agent-cli version --require <version>`. When the program is missing or older, the session start tells the agent to ask you to install it.

## Commands

```
amoniac-agent-cli review env | codex-rules
amoniac-agent-cli review start [diff | plan PLAN_FILE] AGENT
amoniac-agent-cli review prompt diff | prompt plan PLAN_FILE
amoniac-agent-cli review ask REVIEWER DIRECTORY ROUND < question
amoniac-agent-cli review answer DIRECTORY ROUND
amoniac-agent-cli review close REVIEWER
amoniac-agent-cli plan complete PLAN_FILE [--force]
amoniac-agent-cli version [--require VERSION]
```

`review start` writes the review prompt to `$XDG_RUNTIME_DIR/amoniac/reviews/<author>/<debate>/` and starts the reviewer, `claude` or `codex`, in a new herdr terminal with `hc run`. The reviewer can write only in that directory. The texts of the review are in `cmd/amoniac-agent-cli/assets/` and are part of the program.

## Development

```sh
make test
make vet
make build
make install
```

`make install` builds the program with goreleaser for this machine and puts it in `$(PREFIX)/bin`, by default `~/.local/bin`. The version of a local build is the patch after the last tag, with `-dev`.

The tests build the program and run each command as a separate process, with fake `hc` and `herdr-app` programs on `PATH`.

## Release

Push a tag `vX.Y.Z`. The `release` workflow runs goreleaser and publishes the archives to GitHub Releases.
