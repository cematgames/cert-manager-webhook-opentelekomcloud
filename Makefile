GO ?= go

IMAGE_NAME ?= ghcr.io/cematgames/cert-manager-webhook-opentelekomcloud
IMAGE_TAG  ?= v0.3.2

CHART_DIR    := charts/cert-manager-webhook-opentelekomcloud
RELEASE_NAME ?= test

OUT       := $(CURDIR)/_out
TOOLS_BIN := $(CURDIR)/_test/bin

# Pinned tool versions, installed into $(TOOLS_BIN) on first use.
GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION   ?= v1.10.0
SETUP_ENVTEST_VERSION ?= v0.25.3
# Kubernetes version of the envtest binaries (etcd, kube-apiserver, kubectl).
ENVTEST_K8S_VERSION   ?= 1.35.x

GOLANGCI_LINT := $(TOOLS_BIN)/golangci-lint
GOVULNCHECK   := $(TOOLS_BIN)/govulncheck
SETUP_ENVTEST := $(TOOLS_BIN)/setup-envtest

# Disposable OTC DNS zone for the conformance suite, e.g. "example.com.".
TEST_ZONE_NAME ?=

.DEFAULT_GOAL := build

##@ Go

.PHONY: build
build: ## Build all Go packages
	$(GO) build ./...

.PHONY: test
test: ## Run offline unit tests with the race detector
	$(GO) test -race ./...

.PHONY: lint
lint: $(GOLANGCI_LINT) ## Run golangci-lint (incl. conformance-tagged files)
	$(GOLANGCI_LINT) run ./...

.PHONY: vuln
vuln: $(GOVULNCHECK) ## Scan for known vulnerabilities
	$(GOVULNCHECK) ./...

.PHONY: test-conformance
test-conformance: $(SETUP_ENVTEST) ## Run cert-manager conformance against a real OTC zone (needs TEST_ZONE_NAME + credentials secret)
	@test -n "$(TEST_ZONE_NAME)" || { echo "TEST_ZONE_NAME is required (disposable zone only)"; exit 1; }
	@assets="$$($(SETUP_ENVTEST) use -p path --bin-dir $(CURDIR)/_test/envtest $(ENVTEST_K8S_VERSION))" && \
	TEST_ASSET_ETCD="$$assets/etcd" \
	TEST_ASSET_KUBE_APISERVER="$$assets/kube-apiserver" \
	TEST_ASSET_KUBECTL="$$assets/kubectl" \
	TEST_ZONE_NAME="$(TEST_ZONE_NAME)" \
	$(GO) test -tags conformance -count=1 -v ./test/conformance/...

##@ Helm

.PHONY: helm-lint
helm-lint: ## Lint the Helm chart
	helm lint $(CHART_DIR)

.PHONY: rendered-manifest.yaml
rendered-manifest.yaml: $(OUT)/rendered-manifest.yaml ## Render the chart to _out/

$(OUT)/rendered-manifest.yaml: $(shell find $(CHART_DIR)) | $(OUT)
	helm template $(RELEASE_NAME) \
		--namespace cert-manager \
		--set image.repository=$(IMAGE_NAME) \
		--set image.tag=$(IMAGE_TAG) \
		$(CHART_DIR) > $@

##@ Container

.PHONY: docker-build
docker-build: ## Build the container image
	docker build -t "$(IMAGE_NAME):$(IMAGE_TAG)" .

.PHONY: docker-push
docker-push: ## Push the container image
	docker push "$(IMAGE_NAME):$(IMAGE_TAG)"

##@ Misc

.PHONY: clean
clean: ## Remove build and test artifacts
	rm -rf _test $(OUT)

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_.-]+:.*##/ {printf "  %-22s %s\n", $$1, $$2} /^##@/ {printf "\n%s\n", substr($$0, 5)}' $(MAKEFILE_LIST)

$(GOLANGCI_LINT): | $(TOOLS_BIN)
	GOBIN=$(TOOLS_BIN) $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK): | $(TOOLS_BIN)
	GOBIN=$(TOOLS_BIN) $(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

$(SETUP_ENVTEST): | $(TOOLS_BIN)
	GOBIN=$(TOOLS_BIN) $(GO) install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(SETUP_ENVTEST_VERSION)

$(OUT) $(TOOLS_BIN):
	mkdir -p $@
