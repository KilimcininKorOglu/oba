#!/usr/bin/env bash
# Loads the example company into a server, or logs in with each of its accounts.
set -euo pipefail

LDAP_URL="${LDAP_URL:-ldap://localhost:1389}"
ADMIN_DN="${ADMIN_DN:-cn=admin,dc=example,dc=com}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:-admin}"
LDIF="$(cd "$(dirname "$0")/.." && pwd)/examples/company/company.ldif"

fail() {
  printf '[company] ERROR: %s\n' "$*" >&2
  exit 1
}

# Prints "DN<TAB>password<TAB>disabled" for each entry with a password.
accounts() {
  awk '
    function flush() {
      if (password != "") printf "%s\t%s\t%s\n", dn, password, disabled
      dn = password = ""; disabled = "FALSE"
    }
    /^dn: / { dn = substr($0, 5) }
    /^userPassword: / { password = substr($0, 15) }
    /^obaDisabled: / { disabled = $2 }
    /^$/ { flush() }
    END { flush() }
  ' "$LDIF"
}

load() {
  ldapadd -x -H "$LDAP_URL" -D "$ADMIN_DN" -w "$ADMIN_PASSWORD" -f "$LDIF" >/dev/null ||
    fail "not loaded; is the company already in the directory?"
  printf '[company] loaded %s entries\n' "$(grep -c '^dn: ' "$LDIF")"
}

# LDAP result 49 is invalidCredentials.
verify() {
  local dn password disabled want got count=0
  while IFS=$'\t' read -r dn password disabled; do
    want=0
    [[ "$disabled" == "TRUE" ]] && want=49
    got=0
    ldapsearch -x -H "$LDAP_URL" -D "$dn" -w "$password" -b "" -s base >/dev/null 2>&1 </dev/null || got=$?
    [[ "$got" == "$want" ]] || fail "login of ${dn}: result ${got}, want ${want}"
    count=$((count + 1))
  done < <(accounts)
  [[ "$count" -gt 0 ]] || fail "no accounts in ${LDIF}"
  printf '[company] checked the login of %s accounts\n' "$count"
}

for tool in ldapadd ldapsearch; do
  command -v "$tool" >/dev/null 2>&1 || fail "required command not found: $tool"
done

case "${1:-}" in
  load) load ;;
  verify) verify ;;
  *)
    printf 'Usage: scripts/company.sh load|verify\n' >&2
    exit 1
    ;;
esac
