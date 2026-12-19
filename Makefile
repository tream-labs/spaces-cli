VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)
AGENT   := internal/agentbin/bin/space-linux-amd64
TARGETS := darwin_arm64 darwin_amd64 linux_amd64 linux_arm64

.PHONY: build agent test dist

# The Linux build of this program, embedded into every other build so that a laptop can install
# it on a space. Built with the noembed tag so that it does not contain a copy of itself.
agent:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -tags noembed -ldflags "$(LDFLAGS)" -o $(AGENT) ./cmd/space
	gzip -9 -n -f $(AGENT)

build: agent
	go build -trimpath -ldflags "$(LDFLAGS)" -o space ./cmd/space

test:
	go vet ./...
	go test ./...

# Every platform's binary plus checksums, as published on a release.
dist: agent
	mkdir -p dist
	for target in $(TARGETS); do \
		CGO_ENABLED=0 GOOS=$${target%_*} GOARCH=$${target#*_} \
			go build -trimpath -ldflags "$(LDFLAGS)" -o dist/space_$$target ./cmd/space || exit 1; \
	done
	cd dist && (sha256sum space_* 2>/dev/null || shasum -a 256 space_*) > checksums.txt
