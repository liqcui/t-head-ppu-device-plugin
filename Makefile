SHELL := /bin/bash

VERSION ?= v0.1.0
IMAGE_REGISTRY ?= harbor.isuanova.com/suanova
IMAGE_NAME ?= t-head-ppu-device-plugin
IMAGE ?= $(IMAGE_REGISTRY)/$(IMAGE_NAME):$(VERSION)
EXPORTER_IMAGE_NAME ?= t-head-ppu-exporter
EXPORTER_IMAGE ?= $(IMAGE_REGISTRY)/$(EXPORTER_IMAGE_NAME):$(VERSION)
GO ?= go
DOCKER ?= docker

.PHONY: all tidy test fmt vet build build-exporter docker docker-exporter push push-exporter deploy deploy-exporter undeploy undeploy-exporter smoke clean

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

build-exporter:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" \
		-o bin/ppu-exporter ./cmd/ppu-exporter

docker:
	$(DOCKER) build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

docker-exporter:
	$(DOCKER) build -f Dockerfile.exporter --build-arg VERSION=$(VERSION) -t $(EXPORTER_IMAGE) .

push: docker
	$(DOCKER) push $(IMAGE)

push-exporter: docker-exporter
	$(DOCKER) push $(EXPORTER_IMAGE)

deploy:
	kubectl apply -f deploy/daemonset.yaml

deploy-exporter:
	kubectl apply -f deploy/ppu-exporter-daemonset.yaml

undeploy:
	kubectl delete -f deploy/daemonset.yaml --ignore-not-found

undeploy-exporter:
	kubectl delete -f deploy/ppu-exporter-daemonset.yaml --ignore-not-found

smoke:
	kubectl apply -f deploy/pod-smoke.yaml

clean:
	rm -rf bin
