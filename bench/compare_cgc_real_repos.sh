#!/usr/bin/env bash
set -euo pipefail

# Reproducible real-repository comparator runner comparing GoGraphCtx vs CodeGraphContext (cgc)
# and SCIP/compiler tools across the pinned commits in bench/real_repos.json.
#
# Usage:
#   ./bench/compare_cgc_real_repos.sh [WORK_DIR]

WORK_DIR="${1:-/tmp/ggctx-real-bench}"
mkdir -p "${WORK_DIR}/repos" "${WORK_DIR}/reports"

# Pinned real open-source repositories matching bench/real_repos.json (owner/repo|commit|lang)
REPOS=(
  "gin-gonic/gin|862fe25f18811e8f9aa81cc02e16dcc28647a9a0|go"
  "psf/requests|c184a0aa7339f34552864ca8adcd1b9b5191e9ea|python"
  "axios/axios|5fbffd90be5d4bf87ca72e43652b7ad9582b78cd|javascript"
  "colinhacks/zod|5a99d217c8632356dc8eebb9ba9cfc2259fcc936|typescript"
  "hyperium/http|c6381d593b8aeb05bb939c2a1911c8d887084429|rust"
  "google/gson|e44a74aa314719656369f5f6773fe0d358f8a8cd|java"
  "JoshClose/CsvHelper|85f60c5ea6c117c9473788aeb79217231921a717|csharp"
  "lostisland/faraday|37076766be77685a067568653fb8bb7a4e176850|ruby"
  "sinatra/sinatra|2e3f79139154b8bfdaad7ad516f35dcb0e70446a|ruby"
)

echo "Building gographctx and ggctx-bench..."
go build -o "${WORK_DIR}/gographctx" ./cmd/gographctx
go build -o "${WORK_DIR}/ggctx-bench" ./cmd/ggctx-bench

for entry in "${REPOS[@]}"; do
  IFS="|" read -r slug commit_sha lang <<< "${entry}"
  name="${slug//\//_}"
  repo_dir="${WORK_DIR}/repos/${name}"

  if [[ ! -d "${repo_dir}" ]]; then
    echo "Cloning ${slug}@${commit_sha:0:8}..."
    git init -q "${repo_dir}"
    git -C "${repo_dir}" remote add origin "https://github.com/${slug}.git"
    git -C "${repo_dir}" fetch --depth 1 origin "${commit_sha}"
    git -C "${repo_dir}" checkout -q --detach FETCH_HEAD
  fi
  echo "=== Benchmarking ${slug} (${lang} @ ${commit_sha:0:8}) ==="

  "${WORK_DIR}/ggctx-bench" \
    --corpus custom \
    --repo "${repo_dir}" \
    --cli-bin "${WORK_DIR}/gographctx" \
    --tools "gographctx,cgc,scip,ctags,ripgrep" \
    --out-json "${WORK_DIR}/reports/${name}.json" \
    --out-md "${WORK_DIR}/reports/${name}.md"
done

echo "Done. Reports written to ${WORK_DIR}/reports/"
