# The version baked into the binary: the nearest tag, how many commits past
# it, the commit, and "-dirty" when there were uncommitted changes. CI sets it
# explicitly to the tag being released.
VERSION ?= $(shell git describe --tags --always --dirty)
# The commit, for the revision label on service_build_info.
REVISION ?= $(shell git rev-parse HEAD)

# The platforms `make dist` builds for, as GOOS/GOARCH.
PLATFORMS := linux/amd64 linux/arm64

BINARY  := rtl_aclara
PKG     := ./cmd/rtl_aclara
DIST    := dist
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.revision=$(REVISION)

# Static, path-free binaries, the same wherever they're built.
export CGO_ENABLED := 0
GOBUILD := go build -trimpath -ldflags '$(LDFLAGS)'

.PHONY: build test dist clean release-major release-minor release-patch

build:
	$(GOBUILD) -o $(BINARY) $(PKG)

test:
	go test ./...

# One build per platform, plus SHA256SUMS: what goes on a GitHub release.
dist:
	rm -rf $(DIST)
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		name=$(BINARY)_$(VERSION)_$${os}_$${arch}; \
		echo "building $$name"; \
		GOOS=$$os GOARCH=$$arch $(GOBUILD) -o $(DIST)/$$name $(PKG); \
	done
	cd $(DIST) && shasum -a 256 * > SHA256SUMS
	@cat $(DIST)/SHA256SUMS

clean:
	rm -rf $(BINARY) $(DIST)

# Cut a release: bump the newest vX.Y.Z tag, then tag HEAD with it and push
# the tag. The push starts .github/workflows/release.yml, which runs
# `make dist` and publishes the GitHub release.
release-major release-minor release-patch:
	git fetch --tags origin
	@last=$$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || echo v0.0.0); \
	next=$$(echo "$$last" | awk -F. -v part=$(@:release-%=%) '{ \
		sub(/^v/, "", $$1); \
		if (part == "major") { $$1++; $$2 = 0; $$3 = 0 } \
		else if (part == "minor") { $$2++; $$3 = 0 } \
		else { $$3++ } \
		printf "v%d.%d.%d", $$1, $$2, $$3 }'); \
	echo "$$last -> $$next"; \
	git tag -a "$$next" -m "$$next" && git push origin "$$next"
