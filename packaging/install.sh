#!/usr/bin/env bash
# EasyManager installer.
#
# Installs and bootstraps EasyManager on a fresh Ubuntu 26.04 host:
#   - the host services it relies on: MariaDB and chrony;
#   - EasyManager itself: the API and web UI (easymanager-api) and the local
#     maintenance tool (easymanagerctl).
# Then it prints the web UI's address and the one-time setup token. Everything
# else (the first administrator, adopting a cluster) is done in the web UI.
#
# Run it from the extracted release directory:
#   sudo ./install.sh [--listen ADDRESS] [--port PORT] [--yes]
#
# Running it again upgrades EasyManager in place: configuration, the
# database and the encryption key are kept; only the EasyManager API
# restarts. The cluster it holds keeps running meanwhile: EasyManager is
# never in the cluster's data path.
#
# OS updates: Ubuntu keeps installing security updates by itself, but the
# installer makes needrestart list instead of restart and stops unattended-
# upgrades from rebooting.
set -euo pipefail

# apt_update [apt-get update args]: DPkg::Lock::Timeout covers only the dpkg
# lock, not the apt lists lock, so another apt (the apt-daily timer) updating
# at the same moment fails "apt-get update" at once. Wait for it (10 s steps,
# up to 15 minutes); any other failure fails at once.
# shellcheck disable=SC2120
apt_update() {
	local out rc=0 waited=0 step="${APT_LOCK_WAIT:-10}" pid
	while :; do
		rc=0
		out=$(apt-get -q -o DPkg::Lock::Timeout=900 update "$@" 2>&1) || rc=$?
		[ -z "$out" ] || printf '%s\n' "$out"
		[ "$rc" -ne 0 ] || return 0
		printf '%s' "$out" | grep -Eq 'Could not get lock|Unable to lock' || return "$rc"
		[ "$waited" -lt 900 ] || return "$rc"
		pid=$(printf '%s' "$out" | sed -n 's/.*held by process \([0-9][0-9]*\).*/\1/p' | head -n 1)
		echo "waiting for another apt process (${pid:+pid $pid: $(ps -o args= -p "$pid" 2>/dev/null || true)})" >&2
		sleep "$step"
		waited=$((waited + step))
	done
}

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOG=/var/log/easymanager-install.log
PORT=8443
LISTEN=""
ASSUME_YES=0
FORCE_OS=0

usage() {
	cat <<'EOF'
Usage: sudo ./install.sh [options]

  --listen ADDRESS     Address the web UI listens on. Default: the address of
                       the interface that holds the default route. EasyManager
                       never listens on all addresses by default.
  --port PORT          Web UI port (default 8443).
  --yes                Don't ask for confirmation.
  --force-os           Install on a release other than Ubuntu 26.04 (unsupported).
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--listen) LISTEN="${2:?--listen needs an address}"; shift 2 ;;
	--port) PORT="${2:?--port needs a number}"; shift 2 ;;
	--yes | -y) ASSUME_YES=1; shift ;;
	--force-os) FORCE_OS=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
	esac
done

bold=$(tput bold 2>/dev/null || true)
reset=$(tput sgr0 2>/dev/null || true)
step() { printf '%s==>%s %s\n' "$bold" "$reset" "$*"; echo "==> $*" >>"$LOG"; }
note() { printf '    %s\n' "$*"; echo "    $*" >>"$LOG"; }
die() {
	printf 'install: %s\n' "$*" >&2
	echo "install: $*" >>"$LOG" 2>/dev/null || true
	exit 1
}
# run executes a command with its output in the log; on failure it shows the
# end of the log and stops.
run() {
	echo "+ $*" >>"$LOG"
	if ! "$@" >>"$LOG" 2>&1; then
		echo "install: '$*' failed. The end of $LOG:" >&2
		tail -n 25 "$LOG" >&2
		exit 1
	fi
}

# ---------------------------------------------------------------- pre-flight

[ "$(id -u)" -eq 0 ] || die "run as root (sudo ./install.sh)"
: >>"$LOG" && chmod 0600 "$LOG"
echo "---- $(date -Is) easymanager install $(cat "$HERE/VERSION" 2>/dev/null || echo unknown)" >>"$LOG"

for f in bin/easymanager-api bin/easymanagerctl packaging/sql/bootstrap.sql packaging/etc/easymanager.yaml packaging/coredump/setup-coredump.sh; do
	[ -e "$HERE/$f" ] || die "$f is missing: run this from an extracted release (make dist builds one)"
done

step "Checking the host"
[ -d /run/systemd/system ] || die "systemd is not running"
. /etc/os-release
if [ "${ID:-}" != ubuntu ] || [ "${VERSION_ID:-}" != "26.04" ]; then
	[ "$FORCE_OS" -eq 1 ] || die "EasyManager supports Ubuntu 26.04; this is ${PRETTY_NAME:-unknown} (--force-os to try anyway)"
	note "unsupported release ${PRETTY_NAME:-unknown}: continuing because of --force-os"
fi
arch=$(dpkg --print-architecture)
[ "$arch" = amd64 ] || die "EasyManager supports amd64; this host is $arch"
mem_mb=$(awk '/^MemTotal:/ {print int($2/1024)}' /proc/meminfo)
[ "$mem_mb" -ge 3500 ] || die "at least 4 GB of memory is needed; this host has ${mem_mb} MB"
free_gb=$(df -P -BG / | awk 'NR==2 {gsub("G","",$4); print $4}')
[ "$free_gb" -ge 8 ] || die "at least 8 GB free on / is needed; there are ${free_gb} GB"
case "$PORT" in '' | *[!0-9]*) die "--port must be a number" ;; esac
note "${PRETTY_NAME}, ${arch}, ${mem_mb} MB memory, ${free_gb} GB free"

# The web UI listens on one explicit address: the one given, the one already
# configured, or the address of the interface holding the default route.
CONF=/etc/easymanager/easymanager.yaml
configured=""
if [ -f "$CONF" ]; then
	configured=$(sed -n 's/^[[:space:]]*listen:[[:space:]]*\([^[:space:]#]*\).*/\1/p' "$CONF" | head -n1)
fi
default_addr() {
	local fam dev a
	for fam in -4 -6; do
		dev=$(ip "$fam" -o route show default 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "dev") {print $(i + 1); exit}}')
		[ -n "$dev" ] || continue
		a=$(ip "$fam" -o addr show dev "$dev" scope global 2>/dev/null | awk '{split($4, p, "/"); print p[1]; exit}')
		[ -n "$a" ] && { echo "$a"; return; }
	done
}
if [ -n "$LISTEN" ]; then
	listen_addr="$LISTEN"
elif [ -n "$configured" ]; then
	listen_addr=""
else
	listen_addr=$(default_addr)
	[ -n "$listen_addr" ] || die "no default route to pick the web UI address from: pass --listen ADDRESS"
fi
if [ -n "$listen_addr" ]; then
	case "$listen_addr" in
	0.0.0.0 | :: | "[::]") die "listening on all addresses is not allowed; give one address" ;;
	esac
	ip -o addr show | awk '{split($4, p, "/"); print p[1]}' | grep -qxF "$listen_addr" ||
		die "$listen_addr is not an address of this host"
	case "$listen_addr" in
	*:*) listen="[$listen_addr]:$PORT" url="https://[$listen_addr]:$PORT/" ;;
	*) listen="$listen_addr:$PORT" url="https://$listen_addr:$PORT/" ;;
	esac
else
	listen="$configured"
	url="https://$configured/"
fi
note "web UI: $url"

if [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ]; then
	echo
	echo "This installs MariaDB and chrony, and EasyManager, the manager of an"
	echo "Easy5GCore cluster (it reads the cluster through its packet core)."
	read -r -p "Continue? [y/N] " ok
	case "$ok" in y | Y | yes | YES) ;; *) die "cancelled" ;; esac
fi

# ------------------------------------------------------------- OS update policy

# Ubuntu's automatic updates keep installing security fixes, but nothing may
# restart EasyManager's services or reboot the host on its own: needrestart
# only lists, unattended-upgrades never reboots. Done before any package is
# installed, because apt runs needrestart after each install. Both files are
# rewritten on every run (idempotent) and sit next to the distribution's
# files without editing them.
step "Setting the OS update policy (updates install, nothing restarts or reboots by itself)"
for f in packaging/etc/needrestart-easymanager.conf packaging/etc/apt-easymanager-os-updates; do
	[ -e "$HERE/$f" ] || die "$f is missing: run this from an extracted release (make dist builds one)"
done
run install -d -m 0755 /etc/needrestart/conf.d /etc/apt/apt.conf.d
run install -m 0644 "$HERE/packaging/etc/needrestart-easymanager.conf" /etc/needrestart/conf.d/50-easymanager.conf
run install -m 0644 "$HERE/packaging/etc/apt-easymanager-os-updates" /etc/apt/apt.conf.d/52easymanager-os-updates

# ------------------------------------------------------------------ packages

export DEBIAN_FRONTEND=noninteractive
APT=(apt-get -y -q -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --no-install-recommends)
HOST_PKGS=(mariadb-server chrony iproute2 ca-certificates curl)

step "Installing host services (MariaDB, chrony)"
run apt_update
run "${APT[@]}" install "${HOST_PKGS[@]}"
run systemctl enable --now mariadb.service chrony.service

# Crashes: systemd-coredump records each one in the journal and keeps the
# cores compressed, within size caps.
step "Setting up crash recording (systemd-coredump, size caps)"
run bash "$HERE/packaging/coredump/setup-coredump.sh"

# --------------------------------------------------------------- EasyManager

step "Installing EasyManager $(cat "$HERE/VERSION" 2>/dev/null || true)"
getent group easymanager >/dev/null || run groupadd --system easymanager
getent passwd easymanager >/dev/null ||
	run useradd --system --gid easymanager --home-dir /var/lib/easymanager --shell /usr/sbin/nologin easymanager
run install -m 0755 "$HERE"/bin/easymanager-api "$HERE"/bin/easymanagerctl /usr/bin/
run install -m 0644 "$HERE"/packaging/systemd/*.service /etc/systemd/system/
run install -d -m 0750 -o root -g easymanager /etc/easymanager
run install -d -m 0700 /etc/easymanager/credentials
run install -d -m 0750 -o easymanager -g easymanager /var/lib/easymanager
if [ ! -f "$CONF" ]; then
	sed "s|^\([[:space:]]*listen:\).*|\1 $listen|" "$HERE/packaging/etc/easymanager.yaml" >"$CONF.new"
	chown root:easymanager "$CONF.new" && chmod 0640 "$CONF.new" && mv "$CONF.new" "$CONF"
elif [ -n "$LISTEN" ]; then
	sed -i "s|^\([[:space:]]*listen:\).*|\1 $listen|" "$CONF"
fi
if [ ! -f /etc/easymanager/credentials/easymanager-kek.cred ]; then
	# The key that encrypts secrets in the database (the cluster's API
	# tokens among them), sealed with systemd-creds (to the TPM when there
	# is one).
	kek=$(/usr/bin/easymanagerctl kek generate)
	printf %s "$kek" | systemd-creds encrypt --name=easymanager-kek - /etc/easymanager/credentials/easymanager-kek.cred >>"$LOG" 2>&1 ||
		die "sealing the encryption key with systemd-creds failed (see $LOG)"
	unset kek
fi
chmod 0600 /etc/easymanager/credentials/easymanager-kek.cred
run sh -c "mariadb < '$HERE/packaging/sql/bootstrap.sql'"

run systemctl daemon-reload
run systemctl enable easymanager-api.service
run systemctl restart easymanager-api.service

# ------------------------------------------------------------------- finish

step "Waiting for the web UI"
for _ in $(seq 1 60); do
	if curl -sk --max-time 2 -o /dev/null -w '%{http_code}' "https://$listen/api/v1/setup/status" 2>/dev/null | grep -q '^200$'; then
		ready=1
		break
	fi
	sleep 1
done
[ "${ready:-0}" -eq 1 ] || die "the web UI did not come up: journalctl -u easymanager-api"

echo
echo "${bold}EasyManager is installed.${reset}"
echo "  Web UI:  $url"
token=/var/lib/easymanager/setup-token
if [ -s "$token" ]; then
	echo "  Setup token (enter it in the web UI to create the first administrator):"
	echo "           $(cat "$token")"
	echo "  It is also in $token and is removed once the administrator exists."
fi
echo "  The browser warns about the certificate until you trust the appliance CA:"
echo "  download it from System > Certificate after signing in."
echo "  Install log: $LOG"
echo "  Next: sign in, then Cluster > Adopt to read an existing cluster through its packet core."
