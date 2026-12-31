# What a release is built with is fixed: images by digest, Go tools by version and checksum. Dependabot raises
# the FROM lines and tools/go.mod. test/docs/pins_test.go fails for a line that is not fixed.

FROM golangci/golangci-lint:v2.16.0@sha256:8e228091f8898f4c47250baee41ec2a45efe3a4e8d34872a3d041b05ce86ff93 AS golangci-lint

# ---- dev: toolchain for tests, lint and vulnerability checks (needs gcc for -race) ----
FROM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS dev
COPY --from=golangci-lint /usr/bin/golangci-lint /usr/local/bin/golangci-lint
COPY tools/go.mod tools/go.sum /tools/
RUN cd /tools && go install golang.org/x/vuln/cmd/govulncheck
# The source is mounted from the host. In CI it belongs to the runner's user, not root, and git
# refuses to read a repository owned by someone else, so go build fails to stamp VCS info.
RUN git config --system --add safe.directory /src
WORKDIR /src
CMD ["bash"]

# ---- k8s: kind, kubectl and helm for the Kubernetes tutorial (make k8s-tutorial-check) ----
# Talks to the host's Docker through the mounted socket, so kind creates its node containers there.
FROM docker:29.10.2-cli@sha256:cc8dfc3346c62e18fef4a763004e6a4a09edbe23c2796b5a531bc416fea27439 AS k8s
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
FROM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/ ./cmd/... ./examples/city/backend

# ---- gateway runtime ----
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS gateway
COPY --from=build /out/gateway /gateway
USER nonroot
EXPOSE 8080
ENTRYPOINT ["/gateway"]

# ---- stdio to HTTP bridge for desktop MCP clients (run with docker run -i) ----
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS bridge
COPY --from=build /out/gwbridge /gwbridge
USER nonroot
ENTRYPOINT ["/gwbridge"]

# ---- gwctl: manifest checks and preflight, for studios without Go (not published) ----
# docker build --target gwctl -t gamewarden-gwctl . && docker run --rm -v "$PWD:/work:ro" -w /work gamewarden-gwctl validate manifest.yaml
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS gwctl
COPY --from=build /out/gwctl /gwctl
USER nonroot
ENTRYPOINT ["/gwctl"]

# ---- the portal's web pages ----
FROM --platform=$BUILDPLATFORM node:26-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS portal-web
WORKDIR /web
COPY web/portal/package.json web/portal/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/portal/ ./
RUN npm run build

# ---- studio portal (staff sign-in, holds the games' admin keys: private network only) ----
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS portal
COPY --from=build /out/portal /portal
COPY --from=portal-web /web/dist /web
USER nonroot
EXPOSE 8090
ENTRYPOINT ["/portal", "--web-dir=/web"]

# ---- example fake backend runtime ----
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS city-backend
COPY --from=build /out/backend /backend
USER nonroot
EXPOSE 9090
ENTRYPOINT ["/backend"]

# ---- demo: backend + gateway + stdio bridge in one container, for MCP directories (Glama) ----
# DEV ONLY (dev auth, in-memory stores). docker build --target demo -t gamewarden-demo . && docker run -i --rm gamewarden-demo
FROM busybox:1.38-musl@sha256:d08c8fa1bd2ff48a2e28bab531d5076edf66eed42730a526557206210ebe529c AS demo
COPY --from=build /out/gateway /out/gwbridge /out/backend /usr/local/bin/
COPY examples/city/manifest.yaml /etc/gamewarden/manifest.yaml
COPY deploy/glama/start.sh /usr/local/bin/start.sh
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/start.sh"]
