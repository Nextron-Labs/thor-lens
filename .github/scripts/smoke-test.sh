#!/usr/bin/env bash

set -euo pipefail

repository_root="$(git rev-parse --show-toplevel)"
fixture_path="${repository_root}/references/reference-library/samples/user_profile.jsonl"
scenario_dir="${repository_root}/scenarios/built-in"
smoke_root="$(mktemp -d)"
case_name="ci-smoke"
case_path="${smoke_root}/cases/${case_name}"
server_log="${smoke_root}/server.log"
server_pid=""
smoke_port="${THORLENS_SMOKE_PORT:-18080}"

cleanup() {
  exit_code=$?
  if [[ -n "${server_pid}" ]] && kill -0 "${server_pid}" 2>/dev/null; then
    kill "${server_pid}" 2>/dev/null || true
    wait "${server_pid}" 2>/dev/null || true
  fi
  if ((exit_code != 0)) && [[ -f "${server_log}" ]]; then
    echo "THOR Lens server log:" >&2
    cat "${server_log}" >&2
  fi
  rm -rf -- "${smoke_root}"
  trap - EXIT
  exit "${exit_code}"
}
trap cleanup EXIT

"${repository_root}/thorlens" --help | grep --fixed-strings 'Available Commands:' >/dev/null
"${repository_root}/thorlens" --version | grep --fixed-strings 'thorlens version' >/dev/null
"${repository_root}/thorlens" import --help | grep --fixed-strings -- '--log strings' >/dev/null
"${repository_root}/thorlens" serve --help | grep --fixed-strings -- '--case string' >/dev/null
"${repository_root}/thorlens-agents" --help | grep --fixed-strings 'validate' >/dev/null
"${repository_root}/thorlens-agents" --version | grep --fixed-strings 'thorlens-agents version' >/dev/null
"${repository_root}/thorlens-agents" validate --scenario-dir "${scenario_dir}"

(
  cd "${smoke_root}"
  "${repository_root}/thorlens" import \
    --log "${fixture_path}" \
    --case "${case_name}" \
    --workers 1
)

test -f "${case_path}/meta.json"
test -d "${case_path}/events"
if ! find "${case_path}/events" -type f -name '*.parquet' -print -quit | grep -q .; then
  echo "Import did not create a Parquet event file" >&2
  exit 1
fi

"${repository_root}/thorlens" serve \
  --case "${case_path}" \
  --web-dir "${repository_root}/web/dist" \
  --port "${smoke_port}" \
  --mcp-port 0 \
  >"${server_log}" 2>&1 &
server_pid=$!

server_ready=false
for _ in {1..30}; do
  if curl --fail --silent \
    "http://127.0.0.1:${smoke_port}/api/meta" \
    >"${smoke_root}/api-meta.json"; then
    server_ready=true
    break
  fi

  if ! kill -0 "${server_pid}" 2>/dev/null; then
    echo "THOR Lens server exited before becoming ready" >&2
    exit 1
  fi

  sleep 1
done

if [[ "${server_ready}" != true ]]; then
  echo "THOR Lens server did not become ready" >&2
  exit 1
fi

curl --fail --silent --show-error \
  "http://127.0.0.1:${smoke_port}/" \
  >"${smoke_root}/index.html"
curl --fail --silent --show-error \
  "http://127.0.0.1:${smoke_port}/api/events?limit=10" \
  >"${smoke_root}/api-events.json"

jq --exit-status '
  .case_name == "ci-smoke" and
  .input_lines == 3 and
  .normalized_lines == 3 and
  .fallback_lines == 0 and
  .parse_errors == 0 and
  .timeline_rows == 6 and
  .object_type_counts["user profile"] == 6
' "${smoke_root}/api-meta.json" >/dev/null
jq --exit-status '
  (.events | length) == 6 and
  (.has_more == false) and
  all(.events[]; .object_type == "user profile")
' "${smoke_root}/api-events.json" >/dev/null
grep --quiet --fixed-strings '<div id="root"></div>' "${smoke_root}/index.html"

asset_path="$(grep --only-matching --extended-regexp '/assets/[^" ]+\.js' "${smoke_root}/index.html" | sed -n '1p')"
if [[ -z "${asset_path}" ]]; then
  echo "Built frontend did not reference a JavaScript asset" >&2
  exit 1
fi
curl --fail --silent --show-error \
  "http://127.0.0.1:${smoke_port}${asset_path}" \
  >"${smoke_root}/frontend.js"
test -s "${smoke_root}/frontend.js"

echo "THOR Lens binary, import, API, and web UI smoke tests passed."
