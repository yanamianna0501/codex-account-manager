NAME := codex-account-manager
VERSION ?= v2.0.0-dev
LDFLAGS := -s -w -X main.version=$(VERSION)
TARGETS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64

.PHONY: build test race cross-build clean
build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(NAME)$(shell go env GOEXE) .

test:
	go vet ./...
	go test -count=1 ./...
	for f in static/js/*.js; do node --check "$$f" || exit 1; done
	node tests/frontend.mjs

race:
	go test -race -count=1 ./...

cross-build:
	@mkdir -p dist
	@set -e; for pair in $(TARGETS); do \
		os=$${pair%/*}; arch=$${pair#*/}; ext=""; \
		if [ "$$os" = windows ]; then ext=.exe; fi; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" \
			-o "dist/$(NAME)-$$os-$$arch$$ext" .; \
	done

clean:
	@for f in $(NAME) $(NAME).exe coverage.out dist/$(NAME)-*; do \
		if [ -f "$$f" ]; then rm "$$f"; fi; \
	done
	@if [ -d dist ] && [ -z "$$(ls -A dist)" ]; then rmdir dist; fi
