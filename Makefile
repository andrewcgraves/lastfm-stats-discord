# Tool versions are pinned here so a red check means the same thing on every machine.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
DEADCODE      := go run golang.org/x/tools/cmd/deadcode@v0.54.0
FUZZTIME      ?= 10s

.PHONY: check fmt vet lint deadcode test golden fuzz

# check is the one command to run before pushing. CI runs the same target.
check: fmt vet lint deadcode test

fmt:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "$$out"; echo "fmt: run 'gofmt -w .' to fix the files above"; exit 1; fi

vet:
	go vet ./...

lint:
	$(GOLANGCI_LINT) run ./...

deadcode:
	@out="$$($(DEADCODE) -test ./...)" || exit 1; if [ -n "$$out" ]; then echo "$$out"; echo "deadcode: delete the unreachable functions above"; exit 1; fi

test:
	go test -race -count=1 ./...

# golden rewrites the golden files. Review the diff before committing it.
golden:
	go test ./internal/digest -run Golden -update

# fuzz runs every fuzz target for FUZZTIME each. go test allows one target per run.
fuzz:
	@go list ./... | while read -r pkg; do \
		go test "$$pkg" -run '^$$' -list '^Fuzz' | grep '^Fuzz' | while read -r target; do \
			echo "fuzz $$pkg $$target"; \
			go test "$$pkg" -run '^$$' -fuzz "^$$target$$" -fuzztime $(FUZZTIME) || exit 1; \
		done || exit 1; \
	done
