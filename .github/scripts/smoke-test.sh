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

# The binaries that `make build` writes to the repository root, or the
# directory in THORLENS_BIN_DIR, where the release build stages them.
bin_dir="${THORLENS_BIN_DIR:-${repository_root}}"
exe=""
if [[ "${OS:-}" == Windows_NT ]]; then
  exe=".exe"
fi
thorlens="${bin_dir}/thorlens${exe}"
thorlens_agents="${bin_dir}/thorlens-agents${exe}"

# jq on Windows ends raw output lines with CRLF; a header must not carry the CR.
jq_raw() {
  jq --exit-status --raw-output "$@" | tr -d '\r'
}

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

test -f "${fixture_path}"

"${thorlens}" --help | grep --fixed-strings 'Available Commands:' >/dev/null
"${thorlens}" --version | grep --fixed-strings 'thorlens version' >/dev/null
"${thorlens}" import --help | grep --fixed-strings -- '--log stringArray' >/dev/null
"${thorlens}" serve --help | grep --fixed-strings -- '--case string' >/dev/null
"${thorlens_agents}" --help | grep --fixed-strings 'validate' >/dev/null
"${thorlens_agents}" --version | grep --fixed-strings 'thorlens-agents version' >/dev/null
"${thorlens_agents}" validate --scenario-dir "${scenario_dir}"

(
  cd "${smoke_root}"
  "${thorlens}" import \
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

"${thorlens}" serve \
  --cases-dir "${smoke_root}/cases" \
  --port "${smoke_port}" \
  --mcp-port 0 \
  >"${server_log}" 2>&1 &
server_pid=$!

server_ready=false
for _ in {1..30}; do
  if curl --fail --silent \
    "http://127.0.0.1:${smoke_port}/api/app-state" \
    >"${smoke_root}/api-app-state.json"; then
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

jq --exit-status '
  .mode == "setup" and
  (.active_case == null)
' "${smoke_root}/api-app-state.json" >/dev/null

curl --fail --silent --show-error \
  "http://127.0.0.1:${smoke_port}/api/cases" \
  >"${smoke_root}/api-cases.json"
jq --exit-status '
  any(.[];
    .name == "ci-smoke" and
    .input_lines == 3 and
    .timeline_rows == 6 and
    (.removal_token | length) > 0
  )
' "${smoke_root}/api-cases.json" >/dev/null
# shellcheck disable=SC2016 # $case_name is a jq variable.
removal_token="$(jq_raw --arg case_name "${case_name}" '
  .[] | select(.name == $case_name) | .removal_token
' "${smoke_root}/api-cases.json")"

curl --fail --silent --show-error \
  --request POST \
  --header 'X-THOR-Lens-Request: 1' \
  "http://127.0.0.1:${smoke_port}/api/cases/${case_name}/activate" \
  >"${smoke_root}/api-activation.json"
jq --exit-status '
  .mode == "ready" and
  .active_case.name == "ci-smoke" and
  (.mcp.case_activation_id | length) > 0
' "${smoke_root}/api-activation.json" >/dev/null
case_activation_id="$(jq_raw '.mcp.case_activation_id' \
  "${smoke_root}/api-activation.json")"

curl --fail --silent --show-error \
  "http://127.0.0.1:${smoke_port}/api/meta" \
  >"${smoke_root}/api-meta.json"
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

curl --fail --silent --show-error \
  --request POST \
  --header 'X-THOR-Lens-Request: 1' \
  --header "If-Match: \"${case_activation_id}\"" \
  "http://127.0.0.1:${smoke_port}/api/case/close" \
  >"${smoke_root}/api-close.json"
jq --exit-status '
  .mode == "setup" and
  (.active_case == null) and
  (.active_import == null)
' "${smoke_root}/api-close.json" >/dev/null

meta_after_close_status="$(curl --silent --show-error \
  --output "${smoke_root}/api-meta-after-close.json" \
  --write-out '%{http_code}' \
  "http://127.0.0.1:${smoke_port}/api/meta")"
if [[ "${meta_after_close_status}" != "409" ]]; then
  echo "Case API remained available after close (status ${meta_after_close_status})" >&2
  exit 1
fi
jq --exit-status '.error == "no case is active"' \
  "${smoke_root}/api-meta-after-close.json" >/dev/null

curl --fail --silent --show-error \
  --request POST \
  --header 'X-THOR-Lens-Request: 1' \
  "http://127.0.0.1:${smoke_port}/api/cases/${case_name}/activate" \
  >"${smoke_root}/api-reactivation.json"
jq --exit-status '
  .mode == "ready" and
  .active_case.name == "ci-smoke" and
  (.mcp.case_activation_id | length) > 0
' "${smoke_root}/api-reactivation.json" >/dev/null
case_activation_id="$(jq_raw '.mcp.case_activation_id' \
  "${smoke_root}/api-reactivation.json")"

# A binary built without the web UI serves a placeholder page at / instead.
if ! grep --quiet --fixed-strings '<div id="root"></div>' "${smoke_root}/index.html"; then
  echo "::error::The binary does not serve the web UI; did make build embed internal/server/static/dist?" >&2
  head -c 2000 "${smoke_root}/index.html" >&2
  exit 1
fi

asset_path="$(grep --only-matching --extended-regexp '/assets/[^" ]+\.js' "${smoke_root}/index.html" | sed -n '1p')"
if [[ -z "${asset_path}" ]]; then
  echo "Built frontend did not reference a JavaScript asset" >&2
  exit 1
fi
curl --fail --silent --show-error \
  "http://127.0.0.1:${smoke_port}${asset_path}" \
  >"${smoke_root}/frontend.js"
test -s "${smoke_root}/frontend.js"
# Text from the current application's importer and case menu.
for marker in 'Import THOR evidence' 'Switch case'; do
  if ! grep --quiet --fixed-strings "${marker}" "${smoke_root}/frontend.js"; then
    echo "::error::The served web UI (${asset_path}) does not contain \"${marker}\"" >&2
    exit 1
  fi
done

# The release build embeds the third-party notices beside the web UI.
if [[ "${THORLENS_SMOKE_NOTICES:-}" == 1 ]]; then
  curl --fail --silent --show-error \
    "http://127.0.0.1:${smoke_port}/THIRD_PARTY_NOTICES.txt" \
    >"${smoke_root}/notices.txt"
  for marker in 'DuckDB' 'SQLite' 'react-dom'; do
    if ! grep --quiet --fixed-strings "${marker}" "${smoke_root}/notices.txt"; then
      echo "::error::The served /THIRD_PARTY_NOTICES.txt does not name ${marker}" >&2
      exit 1
    fi
  done
fi

curl --fail --silent --show-error \
  --request POST \
  --header 'X-THOR-Lens-Request: 1' \
  --header "If-Match: \"${case_activation_id}\"" \
  "http://127.0.0.1:${smoke_port}/api/case/close" \
  >"${smoke_root}/api-final-close.json"
jq --exit-status '
  .mode == "setup" and
  (.active_case == null) and
  (.active_import == null)
' "${smoke_root}/api-final-close.json" >/dev/null

curl --fail --silent --show-error \
  --request DELETE \
  --header 'X-THOR-Lens-Request: 1' \
  --header "If-Match: \"${removal_token}\"" \
  "http://127.0.0.1:${smoke_port}/api/cases/${case_name}" \
  >"${smoke_root}/api-remove.json"
jq --exit-status --arg case_name "${case_name}" '
  . == {"removed_case": $case_name}
' "${smoke_root}/api-remove.json" >/dev/null

if [[ -e "${case_path}" || -L "${case_path}" ]]; then
  echo "Removed case directory still exists" >&2
  exit 1
fi

curl --fail --silent --show-error \
  "http://127.0.0.1:${smoke_port}/api/cases" \
  >"${smoke_root}/api-cases-after-remove.json"
jq --exit-status --arg case_name "${case_name}" '
  all(.[]; .name != $case_name)
' "${smoke_root}/api-cases-after-remove.json" >/dev/null

test -f "${fixture_path}"

echo "THOR Lens binary, import, API, and web UI smoke tests passed."
