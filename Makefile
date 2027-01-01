.PHONY: redis-oldest-test redis-oldest-check oidc-keycloak-check k8s-tutorial-check k8s-shell k8s-portal-check k8s-portal-shell k8s-docker-desktop-check guides-check guides-lint site-build site-check site-dev all build test vet fmt lint vuln clean docker-all docker-test docker-vet docker-fmt docker-lint docker-vuln docker-shell up down helm-check golive-check deploy-check release-check release-snapshot workflows-check licenses docs-gen site-lint site-spell site-a11y site-ui site-dashes docs-quality

all: fmt vet test build

# Regenerate docs/reference from the code. A test fails when the committed pages are stale.
docs-gen:
	go run ./cmd/docgen

build:
	go build -o bin/ ./cmd/... ./examples/city/backend

test:
	go test -race -count=1 ./...

# Every package with a test that needs Redis. CI runs it with the oldest supported version. On the host use
# redis-oldest-check, which starts that version.
redis-oldest-test:
	go test -race -count=1 $$(grep -rl --include='*_test.go' GAMEWARDEN_TEST_REDIS_ADDR ./internal | xargs -n1 dirname | sort -u)

redis-oldest-check:
	docker compose up -d --wait redis-oldest
	docker compose run --rm -e GAMEWARDEN_TEST_REDIS_ADDR=redis-oldest:6379 dev make redis-oldest-test

vet:
	go vet ./...

fmt:
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

lint:
	golangci-lint run

vuln:
	govulncheck ./...

clean:
	rm -rf bin

# Containerized workflow (preferred). Nothing needs to be installed on the host.
DC = docker compose run --rm dev

docker-all:
	$(DC) make all

docker-test:
	$(DC) make test

docker-vet:
	$(DC) make vet

docker-fmt:
	$(DC) make fmt

docker-lint:
	$(DC) make lint

docker-vuln:
	$(DC) make vuln

docker-shell:
	$(DC) bash

up:
	docker compose up --build

down:
	docker compose down

# Chart, alert rules and dashboard checks, in containers (no host install).
HELM = docker compose run --rm helm
HELM_CHART = /deploy/helm/gamewarden

helm-check:
	$(HELM) lint $(HELM_CHART) -f $(HELM_CHART)/ci/default-values.yaml
	$(HELM) lint $(HELM_CHART) -f $(HELM_CHART)/ci/all-values.yaml
	$(HELM) lint $(HELM_CHART) -f $(HELM_CHART)/ci/golive-values.yaml
	$(HELM) template r $(HELM_CHART) -f $(HELM_CHART)/ci/default-values.yaml > /dev/null
	$(HELM) template r $(HELM_CHART) -f $(HELM_CHART)/ci/golive-values.yaml > /dev/null
	$(HELM) template r $(HELM_CHART) -f $(HELM_CHART)/ci/all-values.yaml > /dev/null
	# Several replicas without a shared Redis are refused.
	$(HELM) template r $(HELM_CHART) -f $(HELM_CHART)/ci/default-values.yaml --set replicaCount=2 2>&1 | grep -q "needs a shared Redis"
	$(HELM) template r $(HELM_CHART) -f $(HELM_CHART)/ci/default-values.yaml --set autoscaling.enabled=true 2>&1 | grep -q "needs a shared Redis"
	$(HELM) lint --strict $(HELM_CHART)-portal -f $(HELM_CHART)-portal/ci/default-values.yaml
	$(HELM) lint --strict $(HELM_CHART)-portal -f $(HELM_CHART)-portal/ci/all-values.yaml
	$(HELM) lint --strict $(HELM_CHART)-portal -f $(HELM_CHART)-portal/ci/local-values.yaml

# Check a values file against docs/guides/go-live-checklist.md: make golive-check VALUES=my-values.yaml
golive-check:
	@test -f "$(VALUES)" || { echo "usage: make golive-check VALUES=my-values.yaml"; exit 2; }
	@docker compose run --rm --no-deps -T dev go run ./deploy/golive deploy/helm/gamewarden/values.yaml - < "$(VALUES)"

deploy-check: helm-check
	docker compose run --rm promtool check rules /deploy/prometheus/alerts.yaml
	docker compose run --rm promtool test rules /deploy/prometheus/alerts_test.yaml
	docker compose run --rm dev python3 -m json.tool deploy/grafana/gamewarden.json > /dev/null

licenses:
	docker compose run --rm licenses

# Release and workflow checks, in containers (no host install). dist/ is gitignored.
release-check:
	docker compose run --rm release check

release-snapshot:
	docker compose run --rm release release --snapshot --clean --skip=publish,sign,sbom

workflows-check:
	docker compose run --rm actionlint

# Project site (Astro Starlight), in a container: Node is never installed on the host.
site-build:
	docker compose run --rm site build

site-check:
	docker compose run --rm site check

site-dev:
	docker compose run --rm --service-ports site dev

# Guides and tutorials. guides-lint checks the Markdown (tutorial pairs, links, manifest blocks,
# troubleshooting coverage) in the dev container. guides-check runs every tutorial script against
# the compose stack, so it needs Docker with Compose v2 and bash on the host, nothing else.
guides-lint:
	docker compose run --rm dev go test -count=1 ./test/docs/...

oidc-keycloak-check:
	bash scripts/oidc-keycloak-check.sh

guides-check: # PART=1/3 runs one of three parts, as CI does
	bash docs/tutorials/run-all.sh $(if $(PART),--part $(PART))

# Tutorial 9 on a throwaway kind cluster (KIND_CLUSTER, default gamewarden-t09). kind, kubectl and
# helm run in the k8s container (scripts/kind-run.sh), which creates the cluster through the host's
# Docker and deletes it afterwards. k8s-shell opens a shell with such a cluster, to follow by hand.
K8S_RUN = docker compose -p gamewarden-k8s run --rm --build -v "$(CURDIR):$(CURDIR)" -w "$(CURDIR)" \
	$(if $(KIND_CLUSTER),-e KIND_CLUSTER=$(KIND_CLUSTER)) k8s

k8s-tutorial-check:
	$(K8S_RUN)

k8s-shell:
	$(K8S_RUN) bash

# Tutorial 18, the studio portal on kind. The shell publishes the portal's port on this computer, for your browser.
K8S_PORTAL_RUN = $(subst run --rm,run --rm -e KIND_CLUSTER=$(or $(KIND_CLUSTER),gamewarden-t18) $(1),$(K8S_RUN))
k8s-portal-check:
	$(call K8S_PORTAL_RUN) bash docs/tutorials/18-run-the-studio-portal-on-kubernetes.sh

k8s-portal-shell:
	$(call K8S_PORTAL_RUN,-p 127.0.0.1:18443:18443) bash

# Tutorial 11: the same on Docker Desktop's Kubernetes (context docker-desktop).
k8s-docker-desktop-check:
	bash docs/tutorials/11-run-it-on-docker-desktop-kubernetes.sh

# Documentation quality gates, all in containers (see AGENTS.md). docs-quality runs every one.
site-lint:
	docker compose run --rm markdownlint

site-spell:
	docker compose run --rm codespell

# Build the site, then audit the built pages: axe WCAG 2 A and AA, no horizontal scroll, no
# console errors, alt text, heading order, in light and dark at 1280 and 390 px.
site-a11y:
	docker compose run --rm site build
	docker compose run --rm site-audit

# Looks at every page like a visitor: styles, buttons, code boxes and every copy button, search, theme, menu and tabs.
# PAGE=guides/18 checks only the pages with that in their address.
site-ui:
	docker compose run --rm site build
	docker compose run --rm site-audit ui $(PAGE)

# The project forbids em dashes in prose. Generated and synced copies are not checked.
site-dashes:
	@if grep -rIn --exclude-dir=node_modules --exclude-dir=.git --exclude-dir=dist --exclude-dir=.astro --exclude-dir=worktrees --exclude-dir=soak-results --exclude-dir=bench-results --exclude-dir=out \
	  -e '—' -e '―' README.md CHANGELOG.md CONTRIBUTING.md SECURITY.md CODE_OF_CONDUCT.md AGENTS.md docs site/src/components site/src/styles site/scripts site/audit examples scripts; then \
	  echo "site-dashes: em dashes found above, use commas, colons or full stops"; exit 1; fi

docs-quality: site-dashes site-lint site-spell site-check site-a11y site-ui
