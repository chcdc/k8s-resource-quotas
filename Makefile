BINARY_NAME=kubectl-resource_quota
VERSION?=$(shell git describe --tags --always --dirty)
LDFLAGS=-ldflags "-X main.version=${VERSION}"
# Same directory as "go install".
INSTALL_DIR?=$(or $(shell go env GOBIN),$(shell go env GOPATH)/bin)
PLATFORMS=linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64

.PHONY: build build-all clean install test lint deps fmt staticcheck check

build:
	go build -v ${LDFLAGS} -o ${BINARY_NAME} .

build-all: $(addprefix build-,${PLATFORMS})

# build-<os>-<arch>, for example build-linux-amd64. Without cgo the Linux
# binaries are static and also run on Alpine.
build-%:
	CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$*)) GOARCH=$(word 2,$(subst -, ,$*)) go build ${LDFLAGS} -o ${BINARY_NAME}-$*$(if $(filter windows-%,$*),.exe) .

install: build
	mkdir -p "${INSTALL_DIR}"
	cp ${BINARY_NAME} "${INSTALL_DIR}/"

clean:
	rm -f ${BINARY_NAME}*

test:
	go test -v ./...

lint:
	golangci-lint run

deps:
	go mod download
	go mod tidy

fmt:
	go fmt ./...

staticcheck:
	@which staticcheck > /dev/null || (echo "Installing staticcheck..." && go install honnef.co/go/tools/cmd/staticcheck@latest)
	staticcheck ./...

check: fmt staticcheck
	go vet ./...
	go test -v ./...
