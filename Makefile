BINARY_NAME=kubectl-resource_quota
VERSION?=$(shell git describe --tags --always --dirty)
LDFLAGS=-ldflags "-X main.version=${VERSION}"
PLATFORMS=linux-amd64 darwin-amd64 darwin-arm64 windows-amd64

.PHONY: build build-all clean install test lint deps fmt staticcheck check

build:
	go build -v ${LDFLAGS} -o ${BINARY_NAME} .

build-all: $(addprefix build-,${PLATFORMS})

# build-<os>-<arch>, for example build-linux-amd64
build-%:
	GOOS=$(word 1,$(subst -, ,$*)) GOARCH=$(word 2,$(subst -, ,$*)) go build ${LDFLAGS} -o ${BINARY_NAME}-$*$(if $(filter windows-%,$*),.exe) .

install: build
	cp ${BINARY_NAME} ${GOPATH}/bin/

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
