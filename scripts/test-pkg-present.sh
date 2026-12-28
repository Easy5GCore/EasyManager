#!/usr/bin/env bash
# Tests pkg_present (packaging/install.sh) against a fake dpkg-query.
set -u
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/dpkg-query" <<'FAKE'
#!/bin/sh
# -W -f=FORMAT [PKG]: only the two formats pkg_present uses.
fmt=""; pkg=""
for a in "$@"; do case "$a" in -f=*) fmt="${a#-f=}" ;; -W) ;; *) pkg="$a" ;; esac; done
if [ -n "$pkg" ]; then
	[ "$pkg" = bind9-dnsutils ] && { printf 'install ok installed'; exit 0; }
	[ "$pkg" = heldpkg ] && { printf 'hold ok installed'; exit 0; }
	exit 1
fi
printf 'install ok installed\tdnsutils (= 1:9.20), other\n'
printf 'deinstall ok config-files\tghost\n'
printf 'install ok installed\t\n'
FAKE
chmod +x "$tmp/dpkg-query"
eval "$(sed -n '/^pkg_present() {$/,/^}$/p' "$root/packaging/install.sh")"
PATH="$tmp:$PATH"
fail=0
check() { # WANT NAME
	pkg_present "$2"; rc=$?
	if { [ "$1" = yes ] && [ $rc -ne 0 ]; } || { [ "$1" = no ] && [ $rc -eq 0 ]; }; then echo "FAIL: $2 expected $1"; fail=1; fi
}
check yes bind9-dnsutils
check yes heldpkg
check yes dnsutils
check yes other
check no ghost
check no missing
# tool_present: the command decides, whatever package brought it.
eval "$(sed -n '/^tool_present() {$/,/^}$/p' "$root/packaging/install.sh")"
printf '#!/bin/sh\nexit 0\n' >"$tmp/dig"
chmod +x "$tmp/dig"
tool_present dnsutils || { echo "FAIL: tool_present dnsutils with dig on PATH"; fail=1; }
tool_present mtr-tiny && [ -z "$(command -v mtr)" ] && { echo "FAIL: tool_present mtr-tiny without mtr"; fail=1; }
tool_present mariadb-server && { echo "FAIL: tool_present accepts a non-tool package"; fail=1; }
[ $fail -eq 0 ] && echo "pkg_present: ok"
exit $fail
