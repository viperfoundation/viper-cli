# viper-cli: make build | start | temp | bot | demo | test | integration | peers | dist
# Extra flags: make start ADDR=host:port ARGS=...; make bot PERSONA=examples/my-persona.md ARGS="-to <key> -first hi"
GO ?= go
ARGS ?=
ADDR ?= 167.235.52.199:3478  # the default Viper relay; ADDR= to use the DHT
PERSONA ?= examples/support-helper.md
VERSION := $(shell git describe --always --dirty 2>/dev/null || echo dev)
TARGETS := darwin/arm64 darwin/amd64 linux/amd64

.PHONY: build start temp bot demo test integration peers dist

build:
	$(GO) build -o viper-cli .

# chat on the default Viper relay with your saved identity (created on first start)
start: build
	./viper-cli $(if $(ADDR),-addr $(ADDR)) $(ARGS)

# the same with a throwaway identity
temp: build
	./viper-cli -temp $(if $(ADDR),-addr $(ADDR)) $(ARGS)

# answer incoming messages with a local model (model server: README, Bot)
bot: build
	./viper-cli -bot $(PERSONA) $(if $(ADDR),-addr $(ADDR)) $(ARGS)

# two bots talk through the relay as peers/agent-a and peers/agent-b (needs a model server, README: Bot)
demo:
	./demo.sh

# unit tests and offline scenarios, no network
test:
	$(GO) test -count=1 .

# user flows against the real relay with the stored peers
integration:
	$(GO) test -tags integration -count=1 -run 'MakePeers|Integration' -v .

# create the two stored test peers (only public keys are printed)
peers:
	$(GO) test -tags integration -count=1 -run TestMakePeers -v .

# static binaries for macOS (arm64, amd64) and Linux (amd64) in dist/, with checksums
dist:
	mkdir -p dist
	for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "-s -w" \
			-o dist/viper-cli-$(VERSION)-$$os-$$arch . || exit 1; \
	done
	cp config.json dist/
	cd dist && shasum -a 256 viper-cli-* > SHA256SUMS && ls -l
