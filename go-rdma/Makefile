.PHONY: build vet test lima-start lima-test clean

## build: compile all packages (works on macOS + Linux)
build:
	go build ./...

## vet: static analysis (works on macOS + Linux)
vet:
	go vet ./...

## test: platform-independent unit tests (works on macOS + Linux)
test:
	go test -v -timeout 60s ./...

## lima-start: create + start Lima VM with SoftRoCE support (macOS only)
##             Requires: brew install lima
lima-start:
	limactl start scripts/lima_rdma.yaml

## lima-test: run full integration tests inside the Lima VM (macOS only)
lima-test:
	limactl shell rdma -- bash -c \
	    'cd $(shell pwd) && sudo bash scripts/setup_rxe.sh && \
	     go test -v -tags integration -timeout 300s ./rdma/'

clean:
	go clean ./...
