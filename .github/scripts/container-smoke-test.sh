#!/usr/bin/env bash
# Runs the THOR Lens container image as a service and checks what the image
# is for: it starts as an unprivileged user, asks for the access token it
# wrote, receives THOR JSON Log v3 records over TCP, and answers MCP calls on
# the received records. A restart keeps the token and the case.
#
#   .github/scripts/container-smoke-test.sh [IMAGE]
#
# Environment:
#   THORLENS_CONTAINER_WEB_PORT     host port for the web interface and MCP (default: 18180)
#   THORLENS_CONTAINER_INGEST_PORT  host port for the network receiver (default: 19443)
#
# It needs docker, curl and jq.

set -euo pipefail

image="${1:-thor-lens:ci}"
web_port="${THORLENS_CONTAINER_WEB_PORT:-18180}"
ingest_port="${THORLENS_CONTAINER_INGEST_PORT:-19443}"
name="thor-lens-smoke-$$"
volume="${name}-data"
base="http://127.0.0.1:${web_port}"

cleanup() {
  exit_code=$?
  if ((exit_code != 0)); then
    echo "THOR Lens container log:" >&2
    docker logs "${name}" >&2 2>&1 || true
  fi
  docker rm -f "${name}" >/dev/null 2>&1 || true
  docker volume rm "${volume}" >/dev/null 2>&1 || true
  trap - EXIT
  exit "${exit_code}"
}
trap cleanup EXIT

fail() {
  echo "container smoke test: $*" >&2
  exit 1
}

# wait_for DESCRIPTION COMMAND... retries the command for up to 60 seconds.
wait_for() {
  description="$1"
  shift
  for _ in $(seq 1 60); do
    if "$@" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  fail "timed out waiting for ${description}"
}

http_status() {
  curl --silent --output /dev/null --write-out '%{http_code}' "$@"
}

start_container() {
  docker run --detach --name "${name}" \
    --publish "127.0.0.1:${web_port}:8080" \
    --publish "127.0.0.1:${ingest_port}:9443" \
    --volume "${volume}:/data" \
    "${image}" >/dev/null
  wait_for "the service to answer /healthz" curl --silent --fail "${base}/healthz"
}

docker volume create "${volume}" >/dev/null
start_container

[[ "$(docker exec "${name}" id -u)" == 10001 ]] || fail "the service does not run as user 10001"
docker exec "${name}" thorlens-agents --version | grep --fixed-strings 'thorlens-agents version' >/dev/null ||
  fail "thorlens-agents is not in the image"

# The first start writes the access token and shows it once, in the part of
# the start output that is about the token.
token="$(docker exec "${name}" cat /data/config/auth-token)"
[[ "${#token}" -ge 40 ]] || fail "the generated access token is shorter than 40 characters"
banner="$(docker logs "${name}" 2>&1)"
grep --fixed-strings --line-regexp "  ${token}" <<<"${banner}" >/dev/null ||
  fail "the start output does not show the new access token on a line of its own"
grep --fixed-strings "New token, kept in /data/config/auth-token." <<<"${banner}" >/dev/null ||
  fail "the start output does not say that the token is new and where it is kept"
grep --fixed-strings "It is the password of this service. There is no user name." <<<"${banner}" >/dev/null ||
  fail "the start output does not say how the token is presented"

[[ "$(http_status "${base}/")" == 401 ]] || fail "the web interface answers without the access token"
[[ "$(http_status "${base}/api/app-state")" == 401 ]] || fail "the API answers without the access token"
[[ "$(http_status --request POST "${base}/mcp")" == 401 ]] || fail "MCP answers without the access token"
[[ "$(http_status --user "analyst:${token}" "${base}/")" == 200 ]] ||
  fail "the web interface refuses the access token as the password"

# A browser gets the sign-in page and, for the token, a cookie.
curl --silent --header 'Accept: text/html' "${base}/" | grep --fixed-strings 'Sign in with the access token' >/dev/null ||
  fail "a browser without the token does not get the sign-in page"
cookies="$(mktemp)"
[[ "$(http_status --cookie-jar "${cookies}" --data-urlencode 'token=not-the-token-0000000' "${base}/sign-in")" == 401 ]] ||
  fail "the sign-in page accepts a wrong token"
[[ "$(http_status --cookie-jar "${cookies}" --data-urlencode "token=${token}" --data-urlencode 'next=/' "${base}/sign-in")" == 303 ]] ||
  fail "the sign-in page refuses the access token"
[[ "$(http_status --cookie "${cookies}" "${base}/api/app-state")" == 200 ]] ||
  fail "the API refuses the cookie of the sign-in page"
rm -f "${cookies}"

authorization="Authorization: Bearer ${token}"
app_state="$(curl --silent --fail --header "${authorization}" "${base}/api/app-state")"
[[ "$(jq -r '.mcp.authentication' <<<"${app_state}")" == token ]] || fail "the setup state does not report token authentication"
[[ "$(jq -r '.mcp.local_only' <<<"${app_state}")" == false ]] || fail "the setup state reports a loopback-only service"
[[ "$(jq -r '.ingestion.enabled' <<<"${app_state}")" == true ]] || fail "the network receiver is not on"

# A THOR 11 scan sends JSON Log v3 records, one per line, over TCP.
now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
meta() {
  printf '{"time":"%s","level":"%s","module":"%s","scan_id":"S-container-smoke","hostname":"smoke-host"}' "${now}" "$1" "$2"
}
records="$(
  printf '{"type":"THOR message","meta":%s,"message":"Thor Version: 11.0.0","fields":{},"log_version":"v3.0.0"}\n' "$(meta Info Startup)"
  printf '{"type":"THOR finding","meta":%s,"message":"Suspicious file found","subject":{"type":"file","path":"/tmp/container-smoke.bin","modified":"2026-01-08T14:05:07Z"},"score":75,"reasons":[],"log_version":"v3.0.0"}\n' "$(meta Warning Filescan)"
)"
exec 3<>"/dev/tcp/127.0.0.1/${ingest_port}"
printf '%s\n' "${records}" >&3
exec 3>&-

case_is_active() {
  [[ "$(curl --silent --fail "${base}/healthz" | jq -r '.case_active')" == true ]]
}
wait_for "the received records to open the receiver case" case_is_active

# The Streamable HTTP session of the calls below, when the service issues one.
mcp_session=""
initialize='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"container-smoke-test","version":"1"}}}'
mcp_session="$(curl --silent --fail --dump-header - --output /dev/null --header "${authorization}" \
  --header 'Content-Type: application/json' --header 'Accept: application/json, text/event-stream' \
  --data "${initialize}" "${base}/mcp" | tr -d '\r' | sed -n 's/^[Mm]cp-[Ss]ession-[Ii]d: //p')"
curl --silent --output /dev/null --header "${authorization}" --header 'Content-Type: application/json' \
  ${mcp_session:+--header "Mcp-Session-Id: ${mcp_session}"} \
  --data '{"jsonrpc":"2.0","method":"notifications/initialized"}' "${base}/mcp"

search='{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_events","arguments":{"query":"container-smoke.bin","limit":5}}}'
found_by_mcp() {
  curl --silent --fail --header "${authorization}" --header 'Content-Type: application/json' \
    --header 'Accept: application/json' ${mcp_session:+--header "Mcp-Session-Id: ${mcp_session}"} \
    --data "${search}" "${base}/mcp" |
    jq -e '.result.content[0].text | fromjson | .events | map(select(.hostname == "smoke-host" and .score == 75)) | length >= 1'
}
wait_for "MCP search_events to return the received finding" found_by_mcp

# The token and the received case are in the volume: a new container has both.
docker rm -f "${name}" >/dev/null
start_container
[[ "$(docker exec "${name}" cat /data/config/auth-token)" == "${token}" ]] || fail "a restart changed the access token"
later="$(docker logs "${name}" 2>&1)"
grep --fixed-strings "${token}" <<<"${later}" >/dev/null && fail "a later start shows the access token"
show="$(sed -n 's/^  Show it  *//p' <<<"${later}")"
[[ "${show}" == "docker exec "*" cat /data/config/auth-token" ]] ||
  fail "a later start does not name the command that shows the access token"
[[ "$(${show})" == "${token}" ]] || fail "the command a later start names does not show the access token"
[[ "$(http_status --header "${authorization}" "${base}/api/app-state")" == 200 ]] ||
  fail "the access token no longer works after a restart"
wait_for "the receiver case to open again after a restart" case_is_active

wait_for "the container health check to report healthy" \
  sh -c "[ \"\$(docker inspect --format '{{.State.Health.Status}}' '${name}')\" = healthy ]"

echo "container smoke test: ${image} passed"
