.PHONY: build install test vet mutation

PREFIX ?= $(HOME)/.local
GOOZE = go run gooze.dev/pkg/gooze@v1.8.0
MUTATION_RUN = $(HOME)/.cache/amoniac-agent-cli-mutation
BASE ?= HEAD
PKG ?= ./...

build:
	go build -o bin/amoniac-agent-cli ./cmd/amoniac-agent-cli

install:
	mkdir -p $(PREFIX)/bin
	goreleaser build --snapshot --clean --single-target --output $(PREFIX)/bin/amoniac-agent-cli

test:
	go test -race ./...

vet:
	go vet ./...

mutation:
	rm -rf $(MUTATION_RUN)
	mkdir -m 700 -p $(MUTATION_RUN) logs/mutation
	trap 'rm -rf $(MUTATION_RUN)' EXIT; \
	TMPDIR=$(MUTATION_RUN) $(GOOZE) run $(PKG) $(if $(CHANGED),--diff $(BASE)) \
		--workspace deep-copy -p $(shell nproc) --mutation-timeout 180 \
		-o logs/mutation --log-output logs/mutation.log; \
	status=$$?; \
	$(GOOZE) report view -o logs/mutation --by-line $(PKG) > logs/mutation.txt; \
	exit $$status
