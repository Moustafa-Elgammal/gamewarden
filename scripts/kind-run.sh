#!/usr/bin/env bash
# Runs a command against a throwaway kind cluster, inside the k8s tools container (Dockerfile
# target k8s), so kind, kubectl and helm are never installed on the host. make k8s-tutorial-check
# and make k8s-shell call it:
#   docker compose run --rm -v "$PWD:$PWD" -w "$PWD" k8s [command ...]
# With no command it runs tutorial 9. The repository is mounted at its host path so that the
# tutorial's own docker compose and docker build calls resolve the same paths on the host.
#
# It creates its own cluster (KIND_CLUSTER, default gamewarden-t09), refuses to start if a cluster
# with that name already exists, and deletes only that cluster on exit. The kubeconfig lives in
# the container, so your own ~/.kube/config is never changed.
set -euo pipefail

CLUSTER="${KIND_CLUSTER:-gamewarden-t09}"
export KUBECONFIG=/tmp/kubeconfig
SELF=$(cat /etc/hostname) # the container id: docker network connect accepts it

[ -S /var/run/docker.sock ] || {
  echo "FAIL: mount the Docker socket (-v /var/run/docker.sock:/var/run/docker.sock)" >&2
  exit 1
}
if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
  echo "FAIL: a kind cluster named $CLUSTER already exists. It is not ours, so it is left alone. Set KIND_CLUSTER to another name." >&2
  exit 1
fi

CREATED=""
cleanup() {
  status=$?
  if [ -n "$CREATED" ]; then
    docker network disconnect kind "$SELF" >/dev/null 2>&1 || true
    echo "==> deleting kind cluster $CLUSTER"
    kind delete cluster --name "$CLUSTER" || true
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "==> creating kind cluster $CLUSTER"
CREATED=yes
kind create cluster --name "$CLUSTER" --wait 180s
# The kubeconfig kind writes points at a port on the host's loopback, which this container cannot
# reach. Join the kind network and use the control plane's internal address instead.
docker network connect kind "$SELF"
kind get kubeconfig --internal --name "$CLUSTER" >"$KUBECONFIG"
kubectl config use-context "kind-$CLUSTER" >/dev/null
SERVER=$(kubectl version -o json | sed -n 's/.*"gitVersion": "\(v[^"]*\)".*/\1/p' | tail -1)
echo "kind $(kind version | awk '{print $2}'), Kubernetes $SERVER, Docker $(docker version --format '{{.Server.Version}}')"

if [ $# -eq 0 ]; then
  set -- bash docs/tutorials/09-run-it-on-kubernetes.sh
fi
K8S_CONTEXT="kind-$CLUSTER" "$@"
