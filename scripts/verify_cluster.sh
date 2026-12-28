#!/usr/bin/env bash
# Checks the promises of docs/cluster-design.md on the running Docker cluster. It
# kills servers and cuts their network while it writes, and removes its entries at
# the end.
set -euo pipefail

BASE_DN="${BASE_DN:-dc=example,dc=com}"
ADMIN_DN="${ADMIN_DN:-cn=admin,${BASE_DN}}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:-admin}"
COMPOSE=(docker compose -f "${COMPOSE_FILE:-docker-compose.cluster.yml}")
NODES=(1 2 3)
MARKER="verify-$(date +%s)-$$"
WORK="$(mktemp -d)"
TOKEN=""
WRITER=""
CUT=""

log() { printf '[verify-cluster] %s\n' "$*"; }

fail() {
  printf '[verify-cluster] ERROR: %s\n' "$*" >&2
  exit 1
}

cleanup() {
  local code=$?
  touch "$WORK/stop"
  [[ -z "$WRITER" ]] || wait "$WRITER" || true
  [[ -z "$CUT" ]] || connect "$CUT" || log "server $CUT has no network"
  "${COMPOSE[@]}" start oba-node1 oba-node2 oba-node3 >/dev/null 2>&1 || log "not all servers run"
  rm -rf "$WORK"
  exit "$code"
}
trap cleanup EXIT

# api METHOD NODE PATH [BODY] prints the answer and then the HTTP status in a line
# of its own. The status is 000 when the server does not answer.
api() {
  local args=(-sS -m 15 -X "$1" -H "Authorization: Bearer $TOKEN" -w '\n%{http_code}')
  [[ $# -lt 4 ]] || args+=(-H 'Content-Type: application/json' -d "$4")
  curl "${args[@]}" "http://localhost:808$2/api/v1$3" 2>/dev/null || true
}

# ok METHOD NODE PATH [BODY] prints the answer of a request that must succeed.
ok() {
  local answer
  answer="$(api "$@")"
  [[ "${answer##*$'\n'}" == 2* ]] || fail "$1 $3 on server $2: ${answer}"
  printf '%s' "${answer%$'\n'*}"
}

urlenc() { jq -rn --arg v "$1" '$v|@uri'; }

user_dn() { printf 'uid=%s,ou=users,%s' "$1" "$BASE_DN"; }

user_body() {
  jq -nc --arg dn "$(user_dn "$1")" --arg uid "$1" \
    '{dn:$dn,attributes:{objectClass:["inetOrgPerson"],uid:[$uid],cn:[$uid],sn:["Test"],mail:[$uid+"@example.com"]}}'
}

# wait_for TEXT COMMAND... repeats the command for a minute.
wait_for() {
  local what="$1" i
  shift
  for ((i = 0; i < 120; i++)); do
    if "$@"; then return 0; fi
    sleep 0.5
  done
  fail "timeout: $what"
}

is_ready() { [[ "$(api GET "$1" /cluster/ready | tail -n 1)" == 200 ]]; }

wait_ready() {
  local node
  for node in "$@"; do wait_for "server $node is ready" is_ready "$node"; done
}

# leader_of NODE prints the leader that a ready server knows, or 0.
leader_of() {
  local answer
  answer="$(api GET "$1" /cluster/ready)"
  if [[ "${answer##*$'\n'}" == 200 ]]; then
    jq -r .leaderId <<<"${answer%$'\n'*}"
  else
    echo 0
  fi
}

others() {
  local node
  for node in "${NODES[@]}"; do [[ "$node" == "$1" ]] || echo "$node"; done
}

# new_leader NODE tells if another server than NODE leads.
new_leader() {
  local node leader
  for node in $(others "$1"); do
    leader="$(leader_of "$node")"
    [[ "$leader" == 0 || "$leader" == "$1" ]] || return 0
  done
  return 1
}

network() { docker inspect -f '{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{end}}' "$("${COMPOSE[@]}" ps -q haproxy)"; }

connect() {
  docker network connect --alias "oba-node$1" "$(network)" "$("${COMPOSE[@]}" ps -q "oba-node$1")"
}

# content NODE prints all entries of a server in a fixed order.
content() {
  ok GET "$1" "/search?baseDN=$(urlenc "$BASE_DN")&scope=sub&filter=$(urlenc '(objectClass=*)')&limit=100000" |
    jq -cS '.entries | sort_by(.dn) | .[]'
}

same_content() {
  local node
  for node in "${NODES[@]}"; do content "$node" >"$WORK/content-$node"; done
  [[ -s "$WORK/content-1" ]] && cmp -s "$WORK/content-1" "$WORK/content-2" && cmp -s "$WORK/content-1" "$WORK/content-3"
}

# write_until_stopped adds users through all servers in turn and records each one
# that a server confirmed.
write_until_stopped() {
  local i=0 uid status
  while [[ ! -e "$WORK/stop" ]]; do
    i=$((i + 1))
    uid="$MARKER-load-$i"
    status="$(api POST "$((i % 3 + 1))" /entries "$(user_body "$uid")" | tail -n 1)"
    if [[ "$status" == 201 ]]; then echo "$uid" >>"$WORK/confirmed"; fi
  done
}

confirmed() { wc -l <"$WORK/confirmed" | tr -d ' '; }

# more_writes COUNT tells if servers confirmed new users since there were COUNT.
more_writes() { (($(confirmed) > $1 + 5)); }

writes_continue() { wait_for "writes work $1" more_writes "$(confirmed)"; }

check_each_server() {
  local node uid found
  for node in "${NODES[@]}"; do
    uid="$MARKER-$node"
    ok POST "$node" /entries "$(user_body "$uid")" >/dev/null
    ok PATCH "$node" "/entries/$(urlenc "$(user_dn "$uid")")" \
      '{"changes":[{"operation":"replace","attribute":"telephoneNumber","values":["555-0101"]}]}' >/dev/null
    found="$(ok GET "$node" "/entries/$(urlenc "$(user_dn "$uid")")" | jq -r '.attributes | with_entries(.key |= ascii_downcase) | .telephonenumber[0]')"
    [[ "$found" == 555-0101 ]] || fail "server $node does not show its own change: $found"
  done
  wait_for "all servers have the same content" same_content
}

check_logs() {
  local node want="" got
  for node in "${NODES[@]}"; do
    got="$(ok GET "$node" "/logs?limit=1000&search=$MARKER" | jq -cS '[.missing_nodes, ([.entries[] | {node, id}] | sort)]')"
    [[ "$(jq -c '[.[1][].node] | unique' <<<"$got")" == '[1,2,3]' ]] || fail "server $node does not show the logs of all servers: $got"
    [[ -z "$want" || "$got" == "$want" ]] || fail "server $node shows other logs than server 1"
    want="$got"
  done
}

kill_server() {
  log "kill -9 of server $1 ($2)"
  "${COMPOSE[@]}" kill -s KILL "oba-node$1" >/dev/null 2>&1
  wait_for "another leader" new_leader "$1"
  writes_continue "without server $1"
  "${COMPOSE[@]}" start "oba-node$1" >/dev/null 2>&1
  wait_ready "$1"
}

cut_network() {
  log "network cut of server $1 (leader)"
  docker network disconnect "$(network)" "$("${COMPOSE[@]}" ps -q "oba-node$1")"
  CUT="$1"
  wait_for "another leader" new_leader "$1"
  writes_continue "without the network of server $1"
  connect "$1"
  CUT=""
  wait_ready "$1"
}

check_confirmed() {
  local missing
  wait_for "all servers have the same content" same_content
  jq -r '.dn' "$WORK/content-1" | sed -n "s/^uid=\($MARKER-load-[0-9]*\),.*/\1/p" | sort >"$WORK/stored"
  missing="$(sort "$WORK/confirmed" | comm -23 - "$WORK/stored")"
  [[ -z "$missing" ]] || fail "confirmed but lost: $missing"
}

remove_entries() {
  local uid
  sed -n "s/.*\"dn\":\"uid=\($MARKER-[^,]*\),.*/\1/p" "$WORK/content-1" >"$WORK/mine"
  while read -r uid; do
    ok DELETE 1 "/entries/$(urlenc "$(user_dn "$uid")")" >/dev/null
  done <"$WORK/mine"
  wait_for "all servers have the same content" same_content
}

for tool in curl docker jq; do
  command -v "$tool" >/dev/null 2>&1 || fail "required command not found: $tool"
done

wait_ready "${NODES[@]}"
TOKEN="$(ok POST 1 /auth/bind "$(jq -nc --arg dn "$ADMIN_DN" --arg password "$ADMIN_PASSWORD" '{$dn,$password}')" | jq -r .token)"
log "all servers are ready, server $(leader_of 1) leads"

log "writes on each server, with a login on server 1"
check_each_server
log "logs of all servers on each server"
check_logs

: >"$WORK/confirmed"
write_until_stopped &
WRITER=$!
writes_continue "with all servers"
kill_server "$(leader_of 1)" leader
kill_server "$(others "$(leader_of 1)" | head -n 1)" follower
cut_network "$(leader_of 1)"
writes_continue "with all servers again"
touch "$WORK/stop"
wait "$WRITER"
WRITER=""

check_confirmed
log "$(confirmed) confirmed writes, none lost, same content on all servers"
remove_entries
log "PASS"
