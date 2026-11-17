#!/usr/bin/env bash
# Build the PhoenixProxy Management Center panel into static/management.html.
# The panel is a Vite single-file build (vite-plugin-singlefile) vendored as the
# management-center/ submodule. static/management.html is a runtime artifact
# (gitignored); the fork's GitHub Releases ship it for auto-update.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${repo_root}/management-center"

bun install
bun run build
cp dist/index.html "${repo_root}/static/management.html"

echo "Built management.html -> ${repo_root}/static/management.html"
