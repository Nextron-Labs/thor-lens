#!/usr/bin/env bash

set -euo pipefail

required_files=(
  Makefile
  Dockerfile
  .dockerignore
  go.mod
  go.sum
  cmd/thorlens/main.go
  cmd/thorlens-agents/main.go
  internal/server/static/placeholder/index.html
  web/package.json
  web/package-lock.json
  web/src/main.tsx
)

ignore_probes=(
  "${required_files[@]}"
  cmd/thorlens
  cmd/thorlens/.ci-ignore-canary
  cmd/thorlens-agents
  cmd/thorlens-agents/.ci-ignore-canary
  internal/config
  internal/config/.ci-ignore-canary
  internal/agents/config
  internal/agents/config/.ci-ignore-canary
)

failed=0

for required_file in "${required_files[@]}"; do
  if ! git ls-files --error-unmatch -- "${required_file}" >/dev/null 2>&1; then
    echo "::error file=${required_file}::Required build file is not tracked by Git"
    failed=1
  fi
done

ignored_paths="$(git check-ignore --no-index --verbose -- "${ignore_probes[@]}" || true)"
if [[ -n "${ignored_paths}" ]]; then
  echo "::error::.gitignore matches required build paths or their source directories"
  echo "${ignored_paths}"
  failed=1
fi

# `make build` writes the web UI here. Committing it would let `go build`
# embed a UI that no longer matches web/src.
web_ui_build=internal/server/static/dist
if [[ -n "$(git ls-files -- "${web_ui_build}")" ]]; then
  echo "::error file=${web_ui_build}::The generated web UI build is tracked by Git"
  failed=1
fi
if ! git check-ignore --no-index --quiet -- "${web_ui_build}/index.html"; then
  echo "::error file=.gitignore::.gitignore does not ignore the generated web UI build in ${web_ui_build}"
  failed=1
fi

if ((failed != 0)); then
  exit 1
fi

echo "All required build files are tracked and excluded from .gitignore rules."
