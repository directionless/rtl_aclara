# The version baked into the binary: the nearest tag, how many commits past
# it, the commit, and "-dirty" when there were uncommitted changes.
VERSION := $(shell git describe --tags --always --dirty)
LDFLAGS := -X main.version=$(VERSION)

.PHONY: build linux-amd64 test

build:
	go build -ldflags '$(LDFLAGS)' ./cmd/rtl_aclara

# A static binary for a Linux machine, such as the one with the stick.
linux-amd64:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o rtl_aclara-linux-amd64 ./cmd/rtl_aclara

test:
	go test ./...
