#!/usr/bin/env bash
# Print the container registry path for this repository's images, for example
#   gitregistry.cnpem.br/<namespace>/edgex-platform
# GitLab names a project's registry after the project path, so nothing here names a person or
# group: the path comes from where the code lives.
#
# Order of precedence:
#   1. REGISTRY            set by hand, used as is (e.g. make release REGISTRY=...)
#   2. CI_REGISTRY_IMAGE   set by GitLab CI for the project being built
#   3. registry_host in stack/manifest.yaml + the GitLab project path of the "origin" remote
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

if [[ -n ${REGISTRY:-} ]]; then
  printf '%s\n' "$REGISTRY"
  exit 0
fi
if [[ -n ${CI_REGISTRY_IMAGE:-} ]]; then
  printf '%s\n' "$CI_REGISTRY_IMAGE"
  exit 0
fi

host=$(sed -n 's/^registry_host: *"\(.*\)"/\1/p' "$ROOT/stack/manifest.yaml")
[[ -n $host ]] || { echo "registry.sh: stack/manifest.yaml has no registry_host" >&2; exit 1; }

url=$(git -C "$ROOT" remote get-url origin 2>/dev/null) || {
  echo "registry.sh: no 'origin' remote; set REGISTRY by hand" >&2
  exit 1
}
# Turn the remote URL into the project path "namespace/project":
#   git@gitlab.example:group/sub/project.git        (SSH, scp style)
#   ssh://git@gitlab.example:2222/group/project.git (SSH, URL style)
#   https://user:token@gitlab.example/group/project.git
path=${url%.git}
case $path in
  *://*) path=${path#*://}; path=${path#*/} ;;  # drop scheme, credentials and host
  *:*)   path=${path#*:} ;;                      # drop "git@host:"
esac
path=${path%/}
[[ $path == */* ]] || { echo "registry.sh: cannot read a project path from '$url'" >&2; exit 1; }
# Registry paths are lower case even when the project path is not.
printf '%s/%s\n' "$host" "$(printf '%s' "$path" | tr '[:upper:]' '[:lower:]')"
