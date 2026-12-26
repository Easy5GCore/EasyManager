#!/usr/bin/env bash
# Test of the installer's answer file (packaging/answers.sh), container-free:
# it runs the parsing and the file steps in a temporary root, with stubbed
# hostnamectl and timedatectl. Run: scripts/test-install-answers.sh
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PRODUCT=easymanager
SUPPORTED="listen port hostname timezone setup_token_sha256 release l3 join"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
export ANS_ROOT="$TMP/root"
export ANS_PRODUCT="$PRODUCT" ANS_SUPPORTED="$SUPPORTED"
mkdir -p "$ANS_ROOT/var/lib/$PRODUCT" "$ANS_ROOT/usr/share/zoneinfo/Europe" "$ANS_ROOT/etc/cloud/cloud.cfg.d" \
	"$ANS_ROOT/var/lib/cloud/instances/i-1" "$TMP/bin"
ln -s instances/i-1 "$ANS_ROOT/var/lib/cloud/instance"
: >"$ANS_ROOT/usr/share/zoneinfo/Europe/Berlin"
# Stubs: record the call instead of changing the machine.
for c in hostnamectl timedatectl; do
	printf '#!/bin/sh\necho "%s $*" >>"%s/calls"\n' "$c" "$TMP" >"$TMP/bin/$c"
	chmod +x "$TMP/bin/$c"
done
export PATH="$TMP/bin:$PATH"
# shellcheck source=packaging/answers.sh
. "$HERE/packaging/answers.sh"

fails=0
ok() { printf 'ok   %s\n' "$1"; }
bad() { printf 'FAIL %s\n' "$1"; fails=$((fails + 1)); }
check() { # check NAME CONDITION-COMMAND...
	local n="$1"
	shift
	if "$@"; then ok "$n"; else bad "$n"; fi
}
refused() { # refused NAME FILE [MESSAGE-PART]
	local out rc=0
	out=$(answers_load "$2" 2>&1) || rc=$?
	if [ "$rc" -eq 2 ] && { [ -z "${3:-}" ] || grep -q -- "$3" <<<"$out"; }; then ok "$1"; else bad "$1 (rc=$rc: $out)"; fi
}
write() { printf '%s\n' "$2" >"$TMP/$1.json"; }

TOKEN=$(printf %s 'a-preseeded-setup-token' | sha256sum | cut -d' ' -f1)
VERIFIER=$(head -c 32 /dev/zero | base64 -w0 | tr -d =)
NOT_AFTER=$(date -u -d '+2 hours' +%Y-%m-%dT%H:%M:%SZ)
REL="$ANS_ROOT/var/tmp/release.tgz"
mkdir -p "$(dirname "$REL")" && echo data >"$REL"
REL_SHA=$(sha256sum "$REL" | cut -d' ' -f1)

write full '{
  "listen": "192.0.2.10", "port": 9443, "hostname": "manager-a.example.test", "timezone": "Europe/Berlin",
  "setup_token_sha256": "'"$TOKEN"'",
  "owner_preseed": {"verifier": "'"$VERIFIER"'", "manager": {"name": "x"}, "not_after": "'"$NOT_AFTER"'"},
  "release": {"path": "/var/tmp/release.tgz", "sha256": "'"$REL_SHA"'"},
  "l3": {"transit_if": "ens19", "transit": "198.51.100.2/24", "gateway": "198.51.100.1", "service": "203.0.113.5/32",
         "mtu": 1500, "service_networks": ["203.0.113.0/24", "198.51.100.0/24"], "ospf_area": "0.0.0.0"},
  "somebody_elses_key": {"a": 1}
}'
if answers_load "$TMP/full.json"; then ok "a full file loads"; else bad "a full file loads"; fi
check "listen and port" test "$A_LISTEN:$A_PORT" = "192.0.2.10:9443"
check "host name and time zone" test "$A_HOSTNAME $A_TIMEZONE" = "manager-a.example.test Europe/Berlin"
check "token hash seen, owner preseed not supported here" test "$A_TOKEN_SHA:$A_HAS_PRESEED" = "$TOKEN:0"
check "l3 values" test "$A_L3 $A_T_IF $A_T_ADDR $A_T_GW $A_SVC $A_T_MTU $A_AREA" = "1 ens19 198.51.100.2/24 198.51.100.1 203.0.113.5/32 1500 0.0.0.0"
check "service networks" test "$A_SVC_NETS" = "203.0.113.0/24,198.51.100.0/24"
check "release recorded" test "$A_RELEASE_SHA" = "$REL_SHA"

# Host name and time zone reach the host tools; cloud-init keeps the name.
answers_apply_host
check "hostnamectl called" grep -qx "hostnamectl set-hostname manager-a.example.test" "$TMP/calls"
check "timedatectl called" grep -qx "timedatectl set-timezone Europe/Berlin" "$TMP/calls"
check "cloud-init keeps the host name" grep -q preserve_hostname "$ANS_ROOT/etc/cloud/cloud.cfg.d/99-easycore-hostname.cfg"

# The token hash lands in the state directory; nothing is shredded (no preseed).
cp "$TMP/full.json" "$ANS_ROOT/etc-answers.json"
echo "stale clear token" >"$ANS_ROOT/var/lib/$PRODUCT/setup-token"
own="$(id -un):$(id -gn)"
answers_install_secrets "$ANS_ROOT/etc-answers.json" "/var/lib/$PRODUCT" "$own"
S="$ANS_ROOT/var/lib/$PRODUCT"
check "token hash stored" test "$(cat "$S/setup-token.sha256")" = "$TOKEN"
check "token hash is 0600" test "$(stat -c %a "$S/setup-token.sha256")" = 600
check "a stale clear token is gone" test ! -e "$S/setup-token"
check "no preseed file is made" test ! -e "$S/owner-preseed.json"
check "the answer file stays" test -e "$ANS_ROOT/etc-answers.json"
write join '{"join": true}'
answers_load "$TMP/join.json"
check "join: true" test "$A_JOIN" = 1
write joinbad '{"join": {"secret": "x"}}'
refused "a preseeded join secret is not supported" "$TMP/joinbad.json" "not supported"
write l3bad '{"l3": {"transit_if": "ens19", "transit": "198.51.100.2/24", "gateway": "198.51.100.1"}}'
refused "an l3 block without a service address" "$TMP/l3bad.json" service
write l3bad2 '{"l3": {"transit_if": "ens19", "transit": "198.51.100.2/24", "gateway": "x", "service": "203.0.113.5"}}'
refused "an l3 gateway that is no address" "$TMP/l3bad2.json" gateway
write l3bad3 '{"l3": {"transit_if": "ens19", "transit": "198.51.100.2/24", "gateway": "198.51.100.1", "service": "203.0.113.5", "extra": 1}}'
refused "an l3 key that is unknown" "$TMP/l3bad3.json" extra
write plain '{"listen": "2001:db8::10", "port": 8443}'
answers_load "$TMP/plain.json"
check "an IPv6 listen address" test "$A_LISTEN" = "2001:db8::10"

# A value in the product's block wins; unknown keys inside it are refused.
write block '{"listen": "192.0.2.10", "'"$PRODUCT"'": {"listen": "192.0.2.20"}}'
answers_load "$TMP/block.json"
check "the product block wins" test "$A_LISTEN" = "192.0.2.20"
write blockbad '{"'"$PRODUCT"'": {"surprise": true}}'
refused "an unknown key in the product block is refused" "$TMP/blockbad.json" surprise
write other '{"someoneelse": {"surprise": true}, "surprise": 1}'
if answers_load "$TMP/other.json"; then ok "unknown keys elsewhere are ignored"; else bad "unknown keys elsewhere are ignored"; fi

# Bad values stop the install before anything changes.
write b1 '{"listen": "0.0.0.0"}';              refused "listening on all addresses" "$TMP/b1.json" "all addresses"
write b2 '{"listen": "not-an-ip"}';             refused "a listen address that is none" "$TMP/b2.json" listen
write b3 '{"port": 70000}';                     refused "a port out of range" "$TMP/b3.json" port
write b4 '{"setup_token_sha256": "abc"}';       refused "a short token hash" "$TMP/b4.json" setup_token_sha256
write b5 '{"timezone": "Mars/Base"}';           refused "an unknown time zone" "$TMP/b5.json" timezone
write b6 '{"timezone": "../../etc/passwd"}';    refused "a time zone with a path in it" "$TMP/b6.json" timezone
write b7 '{"hostname": "bad host; reboot"}';    refused "a bad host name" "$TMP/b7.json" hostname
write b12 '{"release": {"path": "/var/tmp/release.tgz", "sha256": "'"$(printf 0%.0s {1..64})"'"}}'
refused "a release that does not match its hash" "$TMP/b12.json" sha256
write b13 '[1, 2]';                             refused "a file that is not an object" "$TMP/b13.json" object
printf '{' >"$TMP/b14.json";                    refused "a file that is not JSON" "$TMP/b14.json"
refused "a missing file" "$TMP/none.json" "does not exist"
check "nothing was applied for the refused files" test "$(wc -l <"$TMP/calls")" -eq 2

write nopre '{"listen": "192.0.2.10"}'
answers_load "$TMP/nopre.json"
if answers_py preseed "$TMP/nopre.json" 2>/dev/null; then bad "a preseed is made on EasyManager"; else ok "no preseed is made on EasyManager"; fi

if [ "$fails" -ne 0 ]; then
	printf '%d check(s) failed\n' "$fails" >&2
	exit 1
fi
echo "all checks passed"
