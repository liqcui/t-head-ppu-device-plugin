SHELL := /bin/bash

VERSION ?= v0.1.0
IMAGE_REGISTRY ?= harbor.isuanova.com/suanova
IMAGE_NAME ?= t-head-ppu-device-plugin
IMAGE ?= $(IMAGE_REGISTRY)/$(IMAGE_NAME):$(VERSION)
GO ?= go
DOCKER ?= docker

.PHONY: all tidy test fmt vet build docker push deploy undeploy smoke clean

all: test build

tidy:
	$(GO) mod tidy

test:
	$(GO) test ./...

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

vet:
	$(GO) vet ./...

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" \
		-o bin/ppu-device-plugin ./cmd/ppu-device-plugin

docker:
	$(DOCKER) build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

push: docker
	$(DOCKER) push $(IMAGE)

deploy:
	kubectl apply -f deploy/daemonset.yaml

undeploy:
	kubectl delete -f deploy/daemonset.yaml --ignore-not-found

smoke:
	kubectl apply -f deploy/pod-smoke.yaml

clean:
	rm -rf bin
