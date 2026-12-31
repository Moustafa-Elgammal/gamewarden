# syntax=docker/dockerfile:1
ARG GO_VERSION=1.26

# ---- dev: toolchain for tests, lint and vulnerability checks (needs gcc for -race) ----
FROM golang:${GO_VERSION}-bookworm AS dev
RUN go install golang.org/x/vuln/cmd/govulncheck@latest \
 && curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/HEAD/install.sh | sh -s -- -b /usr/local/bin
# The source is mounted from the host. In CI it belongs to the runner's user, not root, and git
# refuses to read a repository owned by someone else, so go build fails to stamp VCS info.
RUN git config --system --add safe.directory /src
WORKDIR /src
CMD ["bash"]

# ---- k8s: kind, kubectl and helm for the Kubernetes tutorial (make k8s-tutorial-check) ----
# Talks to the host's Docker through the mounted socket, so kind creates its node containers there.
FROM docker:29.10.2-cli AS k8s
ARG TARGETARCH
ARG KIND_VERSION=v0.33.0
ARG KUBECTL_VERSION=v1.37.3
ARG HELM_VERSION=v3.22.1
RUN apk add --no-cache bash curl openssl coreutils \
 && curl -fsSLo /usr/local/bin/kind "https://kind.sigs.k8s.io/dl/${KIND_VERSION}/kind-linux-${TARGETARCH}" \
 && curl -fsSLo /tmp/kind.sha256 "https://kind.sigs.k8s.io/dl/${KIND_VERSION}/kind-linux-${TARGETARCH}.sha256sum" \
 && echo "$(cut -d' ' -f1 /tmp/kind.sha256)  /usr/local/bin/kind" | sha256sum -c - \
 && curl -fsSLo /usr/local/bin/kubectl "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl" \
 && echo "$(curl -fsSL "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl.sha256")  /usr/local/bin/kubectl" | sha256sum -c - \
 && curl -fsSLo /tmp/helm.tgz "https://get.helm.sh/helm-${HELM_VERSION}-linux-${TARGETARCH}.tar.gz" \
 && echo "$(curl -fsSL "https://get.helm.sh/helm-${HELM_VERSION}-linux-${TARGETARCH}.tar.gz.sha256sum" | cut -d' ' -f1)  /tmp/helm.tgz" | sha256sum -c - \
 && tar -xzf /tmp/helm.tgz -C /tmp && mv "/tmp/linux-${TARGETARCH}/helm" /usr/local/bin/helm \
 && chmod +x /usr/local/bin/kind /usr/local/bin/kubectl /usr/local/bin/helm \
 && rm -rf /tmp/* \
 && docker compose version && docker buildx version && kind version && kubectl version --client && helm version
CMD ["bash"]

# ---- build: static binaries ----
FROM golang:${GO_VERSION}-bookworm AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/ ./cmd/... ./examples/city/backend

# ---- gateway runtime ----
FROM gcr.io/distroless/static-debian12:nonroot AS gateway
COPY --from=build /out/gateway /gateway
USER nonroot
EXPOSE 8080
ENTRYPOINT ["/gateway"]

# ---- stdio to HTTP bridge for desktop MCP clients (run with docker run -i) ----
FROM gcr.io/distroless/static-debian12:nonroot AS bridge
COPY --from=build /out/gwbridge /gwbridge
USER nonroot
ENTRYPOINT ["/gwbridge"]

# ---- the portal's web pages ----
FROM --platform=$BUILDPLATFORM node:26-slim AS portal-web
WORKDIR /web
COPY web/portal/package.json web/portal/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/portal/ ./
RUN npm run build

# ---- studio portal (staff sign-in, holds the games' admin keys: private network only) ----
FROM gcr.io/distroless/static-debian12:nonroot AS portal
COPY --from=build /out/portal /portal
COPY --from=portal-web /web/dist /web
USER nonroot
EXPOSE 8090
ENTRYPOINT ["/portal", "--web-dir=/web"]

# ---- example fake backend runtime ----
FROM gcr.io/distroless/static-debian12:nonroot AS city-backend
COPY --from=build /out/backend /backend
USER nonroot
EXPOSE 9090
ENTRYPOINT ["/backend"]

# ---- demo: backend + gateway + stdio bridge in one container, for MCP directories (Glama) ----
# DEV ONLY (dev auth, in-memory stores). docker build --target demo -t gamewarden-demo . && docker run -i --rm gamewarden-demo
FROM busybox:1.38-musl AS demo
COPY --from=build /out/gateway /out/gwbridge /out/backend /usr/local/bin/
COPY examples/city/manifest.yaml /etc/gamewarden/manifest.yaml
COPY deploy/glama/start.sh /usr/local/bin/start.sh
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/start.sh"]
