GO ?= go

# Where the image and the chart are published (D3: GHCR). Releases are built by .github/workflows/release.yml
# on a tag vX.Y.Z; these variables are for local builds and pushes to any OCI registry, e.g.
#   make docker-push helm-push REGISTRY=registry.example.com REGISTRY_NAMESPACE=<namespace>
REGISTRY           ?= ghcr.io
REGISTRY_NAMESPACE ?= cematgames
IMAGE_REPOSITORY   ?= $(REGISTRY_NAMESPACE)/cert-manager-webhook-opentelekomcloud
IMAGE_NAME         ?= $(REGISTRY)/$(IMAGE_REPOSITORY)
CHART_REGISTRY     ?= oci://$(REGISTRY)/$(REGISTRY_NAMESPACE)/charts
CHART_VERSION      := $(shell awk '/^version:/ {print $$2}' charts/cert-manager-webhook-opentelekomcloud/Chart.yaml)
# The image tag follows the chart's appVersion, as in a release.
IMAGE_TAG          ?= $(shell awk '/^appVersion:/ {gsub(/"/, "", $$2); print $$2}' charts/cert-manager-webhook-opentelekomcloud/Chart.yaml)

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

# Image build metadata. SOURCE_DATE_EPOCH (last commit time) makes image timestamps reproducible.
VERSION           ?= $(IMAGE_TAG)
SOURCE_DATE_EPOCH ?= $(shell git log -1 --format=%ct 2>/dev/null || echo 0)

# Disposable OTC DNS zone for the conformance suite, e.g. "example.com.".
TEST_ZONE_NAME ?=
# Secret generated for the conformance suite; its name must match testdata/opentelekomcloud/config.json.
CONFORMANCE_SECRET_NAME := cert-manager-webhook-opentelekomcloud-creds
CONFORMANCE_SECRET_FILE := testdata/opentelekomcloud/secret.generated.yaml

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

.PHONY: test-integration
test-integration: | $(OUT) ## Run integration tests against a real OTC zone (needs TEST_ZONE_NAME, OS_ACCESS_KEY, OS_SECRET_KEY)
	@test -n "$(TEST_ZONE_NAME)" || { echo "TEST_ZONE_NAME is required (disposable zone only)"; exit 1; }
	@case "$(TEST_ZONE_NAME)" in *.) ;; *) echo "TEST_ZONE_NAME must end with a dot, e.g. $(TEST_ZONE_NAME)."; exit 1;; esac
	@test -n "$$OS_ACCESS_KEY" && test -n "$$OS_SECRET_KEY" || { echo "OS_ACCESS_KEY and OS_SECRET_KEY are required"; exit 1; }
	set -o pipefail; TEST_ZONE_NAME="$(TEST_ZONE_NAME)" \
	$(GO) test -tags integration -count=1 -v -timeout 30m -run '^TestIntegration' ./pkg/dns/ 2>&1 | tee $(OUT)/integration.log
	@echo "Measurements:"; grep 'RESULT' $(OUT)/integration.log || true

.PHONY: test-conformance
test-conformance: $(SETUP_ENVTEST) ## Run cert-manager conformance against a real OTC zone (needs TEST_ZONE_NAME, OS_ACCESS_KEY, OS_SECRET_KEY)
	@test -n "$(TEST_ZONE_NAME)" || { echo "TEST_ZONE_NAME is required (disposable zone only)"; exit 1; }
	@case "$(TEST_ZONE_NAME)" in *.) ;; *) echo "TEST_ZONE_NAME must end with a dot, e.g. $(TEST_ZONE_NAME)."; exit 1;; esac
	@test -n "$$OS_ACCESS_KEY" && test -n "$$OS_SECRET_KEY" || { echo "OS_ACCESS_KEY and OS_SECRET_KEY are required"; exit 1; }
	@# The suite applies every YAML file in the manifest dir to its test API server. The webhook reads the
	@# credentials from this Secret, as in production. The file is gitignored and removed after the run.
	@umask 077 && printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\ntype: Opaque\ndata:\n  accessKey: %s\n  secretKey: %s\n' \
		"$(CONFORMANCE_SECRET_NAME)" "$$(printf %s "$$OS_ACCESS_KEY" | base64 | tr -d '\n')" "$$(printf %s "$$OS_SECRET_KEY" | base64 | tr -d '\n')" \
		> $(CONFORMANCE_SECRET_FILE)
	@trap 'rm -f $(CONFORMANCE_SECRET_FILE)' EXIT; \
	assets="$$($(SETUP_ENVTEST) use -p path --bin-dir $(CURDIR)/_test/envtest $(ENVTEST_K8S_VERSION))" && \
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
		--set image.registry=$(REGISTRY) \
		--set image.repository=$(IMAGE_REPOSITORY) \
		--set image.tag=$(IMAGE_TAG) \
		$(CHART_DIR) > $@

.PHONY: helm-package
helm-package: | $(OUT) ## Package the chart into _out/
	helm package $(CHART_DIR) --destination $(OUT)

.PHONY: helm-push
helm-push: helm-package ## Push the chart to CHART_REGISTRY (run `helm registry login` first)
	helm push $(OUT)/$(notdir $(CHART_DIR))-$(CHART_VERSION).tgz $(CHART_REGISTRY)

##@ Container

.PHONY: docker-build
docker-build: ## Build the container image
	docker build \
		--build-arg VERSION="$(VERSION)" \
		--build-arg SOURCE_DATE_EPOCH="$(SOURCE_DATE_EPOCH)" \
		-t "$(IMAGE_NAME):$(IMAGE_TAG)" .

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
