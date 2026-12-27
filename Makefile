# Tool versions are pinned here so a red check means the same thing on every machine.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
DEADCODE      := go run golang.org/x/tools/cmd/deadcode@v0.54.0
GREMLINS      := go run github.com/go-gremlins/gremlins/cmd/gremlins@v0.10.2
FUZZTIME      ?= 10s
BASE          ?= origin/main

.PHONY: check fmt tidy vet lint deadcode test golden fuzz mutate mutate-diff verify

# check is the one command to run before pushing. CI runs the same target. Its
# parts do not depend on each other, so they run at the same time.
check:
	@$(MAKE) --no-print-directory -j6 fmt tidy vet lint deadcode test

fmt:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "$$out"; echo "fmt: run 'gofmt -w .' to fix the files above"; exit 1; fi

tidy:
	@go mod tidy -diff || { echo "tidy: run 'go mod tidy' to apply the diff above"; exit 1; }

vet:
	go vet ./...

lint:
	$(GOLANGCI_LINT) run ./...

deadcode:
	@out="$$($(DEADCODE) -test ./...)" || exit 1; if [ -n "$$out" ]; then echo "$$out"; echo "deadcode: delete the unreachable functions above"; exit 1; fi

# The store tests skip without a database, so give them one.
test:
	scripts/with-postgres.sh go test -race -count=1 ./...

# golden rewrites the golden files. Review the diff before committing it.
golden:
	go test ./internal/bot ./internal/digest -run Golden -update

# fuzz runs every fuzz target for FUZZTIME each. go test allows one target per run.
fuzz:
	@go list ./... | while read -r pkg; do \
		go test "$$pkg" -run '^$$' -list '^Fuzz' | grep '^Fuzz' | while read -r target; do \
			echo "fuzz $$pkg $$target"; \
			go test "$$pkg" -run '^$$' -fuzz "^$$target$$" -fuzztime $(FUZZTIME) || exit 1; \
		done || exit 1; \
	done

# mutate plants small bugs and lists the ones no test catches (LIVED).
# .gremlins.yaml holds the thresholds. mutate-diff plants them only in lines
# that differ from BASE, which is quick enough for every pull request.
mutate:
	scripts/with-postgres.sh $(GREMLINS) unleash --schemata .

mutate-diff:
	scripts/with-postgres.sh $(GREMLINS) unleash --schemata --diff $(BASE) .

# verify runs the production image against a fake Discord and fake listening
# services, and checks what members see. It needs no bot token.
verify:
	go run ./cmd/verify all
