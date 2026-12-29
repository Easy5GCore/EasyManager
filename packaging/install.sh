#!/usr/bin/env bash
# EasyManager installer.
#
# Installs and bootstraps EasyManager on a fresh Ubuntu 26.04 host:
#   - the host services it relies on: MariaDB, chrony, FRR (the routed L3 network's
#     OSPF), nftables and rsyslog;
#   - the host tools it uses: iproute2, curl, ca-certificates, cloud-guest-utils
#     (growpart), and the diagnostics' ping, traceroute, mtr, dig and tcpdump;
#   - EasyManager itself: the API and web UI (easymanager-api) and the local
#     maintenance tool (easymanagerctl).
# Then it prints the web UI's address and the one-time setup token. Everything
# else (the first administrator, adopting a cluster) is done in the web UI.
#
# Run it from the extracted release directory:
#   sudo ./install.sh [--listen ADDRESS] [--port PORT] [--yes]
#   sudo ./install.sh --l3 --transit-if IF --transit CIDR --gateway IP --service IP/32 \
#        [--mtu N] [--service-networks LIST] [--ospf-area AREA] [--yes]
#   sudo ./install.sh --join [--listen ADDRESS] [--yes]
#   sudo ./install.sh --answers FILE
#
# --answers FILE is the unattended install (cloud-init): a JSON answer file
# with the address, the host name, a preseeded setup token hash and, for the L3
# network, the same values as the --l3 flags (packaging/answers.sh and
# docs/guides/unattended-install.md). The skill that creates the VM uses it.
#
# --l3 also gives EasyManager its own routed network (docs/guides/network.md):
# a transit NIC, a service /32 and OSPF through FRR. Without it the network of
# an existing host is not touched, and a fresh install is management-only.
#
# --join installs this host as the SECOND node of an EasyManager pair: it is
# installed without a network of its own (the pair's addresses come from the
# active node, sealed with a one-time join code), and the installer prints the
# join code and this node's certificate fingerprint. Enter them under System >
# High Availability > Add Second Node on the node that is already running
# (docs/guides/high-availability.md).
#
# --upgrade refuses a first install: it is for a host that runs EasyManager already (the release-push upgrade runs it as
# "install.sh --yes --upgrade --offline --job ID"). --offline never uses apt: the host services must be installed
# already, and nothing is downloaded. --job ID names the upgrade job in the install log. Both are additive: without
# them the installer behaves as before.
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
PORT_SET=0
ANSWERS=""
KEEP_ANSWERS=0
JOIN=0
UPGRADE=0 OFFLINE=0 JOB_ID=""
L3=0 T_IF="" T_ADDR="" T_GW="" SVC="" T_MTU="" SVC_NETS="" AREA="0.0.0.0"

usage() {
	cat <<'EOF'
Usage: sudo ./install.sh [options]

  --listen ADDRESS     Address the web UI listens on. Default: the address of
                       the interface that holds the default route. EasyManager
                       never listens on all addresses by default.
  --port PORT          Web UI port (default 8443).
  --yes                Don't ask for confirmation.
  --force-os           Install on a release other than Ubuntu 26.04 (unsupported).
  --answers FILE       Unattended: read the answers (JSON) from FILE (implies --yes).
                       Flags win over the file. The file is kept (it holds no secret
                       here: only a hash and the network values).
  --keep-answers       Accepted for the other installers' sake; this one never shreds.
  --upgrade            Refuse a first install: this host must run EasyManager already.
  --offline            Use no package source: the host services must be installed.
  --job ID             The release-push upgrade job this run belongs to (log only).
  --join               Install as the second node of a pair: no L3 options (the
                       active node brings the network), and a one-time join code
                       is printed to enter on the active node.

L3 network (all of --transit-if, --transit, --gateway and --service are needed):
  --l3                 Give EasyManager its own routed network on the transit.
  --transit-if IF      The transit NIC (never the management one).
  --transit CIDR       Its address, for example 198.51.100.2/24.
  --gateway IP         The transit network's router (default route of table 200).
  --service IP/32      EasyManager's service /32, announced into OSPF.
  --mtu N              The transit NIC's MTU (default: leave it).
  --service-networks LIST
                       Comma-separated networks whose /32s are imported from OSPF
                       (default: the /24 of the service address).
  --ospf-area AREA     The OSPF area (default 0.0.0.0).
  The change is applied without the 120 s confirm: the installer runs at the
  console or over SSH on management, so a revert is not needed.
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--listen) LISTEN="${2:?--listen needs an address}"; shift 2 ;;
	--port) PORT="${2:?--port needs a number}"; PORT_SET=1; shift 2 ;;
	--answers) ANSWERS="${2:?--answers needs a file}"; ASSUME_YES=1; shift 2 ;;
	--keep-answers) KEEP_ANSWERS=1; shift ;;
	--yes | -y) ASSUME_YES=1; shift ;;
	--force-os) FORCE_OS=1; shift ;;
	--join) JOIN=1; shift ;;
	--upgrade) UPGRADE=1; shift ;;
	--offline) OFFLINE=1; shift ;;
	--job) JOB_ID="${2:?--job needs an id}"; shift 2 ;;
	--l3) L3=1; shift ;;
	--transit-if) T_IF="${2:?--transit-if needs an interface}"; shift 2 ;;
	--transit) T_ADDR="${2:?--transit needs an address in CIDR form}"; shift 2 ;;
	--gateway) T_GW="${2:?--gateway needs an address}"; shift 2 ;;
	--service) SVC="${2:?--service needs an address}"; shift 2 ;;
	--mtu) T_MTU="${2:?--mtu needs a number}"; shift 2 ;;
	--service-networks) SVC_NETS="${2:?--service-networks needs a list}"; shift 2 ;;
	--ospf-area) AREA="${2:?--ospf-area needs an area}"; shift 2 ;;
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
echo "---- $(date -Is) easymanager install $(cat "$HERE/VERSION" 2>/dev/null || echo unknown)${JOB_ID:+ (upgrade job $JOB_ID)}" >>"$LOG"
if [ "$UPGRADE" -eq 1 ]; then
	[ -x /usr/bin/easymanager-api ] && [ -f /etc/easymanager/easymanager.yaml ] ||
		die "--upgrade is for a host that runs EasyManager already; this is a first install (run it without --upgrade)"
	[ "$JOIN" -eq 0 ] && [ "$L3" -eq 0 ] || die "--upgrade changes no network or pairing: leave --join and --l3 out"
fi

for f in bin/easymanager-api bin/easymanagerctl packaging/answers.sh packaging/sql/bootstrap.sql packaging/etc/easymanager.yaml packaging/coredump/setup-coredump.sh; do
	[ -e "$HERE/$f" ] || die "$f is missing: run this from an extracted release (make dist builds one)"
done

# The answer file (unattended install): read and checked first, so a mistake in
# it stops the install before anything changes. Flags win over the file.
ANS_PRODUCT=easymanager
ANS_SUPPORTED="listen port hostname timezone setup_token_sha256 release l3 join"
ANS_KEEP="$KEEP_ANSWERS"
# shellcheck source=packaging/answers.sh
. "$HERE/packaging/answers.sh"
if [ -n "$ANSWERS" ]; then
	step "Reading the answer file $ANSWERS"
	answers_load "$ANSWERS" || die "the answer file is not usable (nothing was changed)"
	[ -n "$LISTEN" ] || LISTEN="$A_LISTEN"
	if [ "$PORT_SET" -eq 0 ] && [ -n "$A_PORT" ]; then PORT="$A_PORT"; fi
	[ "$A_JOIN" != 1 ] || JOIN=1
	if [ "$L3" -eq 0 ] && [ "$A_L3" = 1 ]; then
		L3=1 T_IF="$A_T_IF" T_ADDR="$A_T_ADDR" T_GW="$A_T_GW" SVC="$A_SVC" T_MTU="$A_T_MTU" SVC_NETS="$A_SVC_NETS"
		[ -z "$A_AREA" ] || AREA="$A_AREA"
	fi
	note "answers: listen=${A_LISTEN:--} port=${A_PORT:--} hostname=${A_HOSTNAME:--} timezone=${A_TIMEZONE:--} setup token hash=$([ -n "$A_TOKEN_SHA" ] && echo yes || echo no) l3=$([ "$A_L3" = 1 ] && echo yes || echo no) join=$([ "$A_JOIN" = 1 ] && echo yes || echo no)"
fi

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
[ "$JOIN" -eq 0 ] || [ "$L3" -eq 0 ] || die "--join and --l3 do not go together: the active node sends this node's network with the pair"
if [ "$L3" -eq 1 ]; then
	[ -n "$T_IF" ] && [ -n "$T_ADDR" ] && [ -n "$T_GW" ] && [ -n "$SVC" ] ||
		die "--l3 needs --transit-if, --transit, --gateway and --service"
	ip link show dev "$T_IF" >/dev/null 2>&1 || die "--transit-if $T_IF is not an interface of this host"
	T_MTU="${T_MTU:-0}"
	case "$T_MTU" in *[!0-9]*) die "--mtu must be a number" ;; esac
	case "$SVC" in */*) ;; *) SVC="$SVC/32" ;; esac
	[ -n "$SVC_NETS" ] || SVC_NETS="${SVC%.*}.0/24"
	note "L3 network: transit $T_IF $T_ADDR via $T_GW, service $SVC, importing /32s from $SVC_NETS"
elif [ -n "$T_IF$T_ADDR$T_GW$SVC$T_MTU$SVC_NETS" ]; then
	die "the transit options need --l3"
fi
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

if [ -n "$ANSWERS" ]; then
	step "Applying the answers (host name, time zone)"
	answers_apply_host || die "setting the host name or the time zone failed (see the messages above)"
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
# nftables (the firewall), rsyslog (log shipping) and cloud-guest-utils (growpart) belong to the OS settings API; the
# ping, traceroute, mtr, dig and tcpdump tools to the diagnostics API (/diag).
# pkg_present PKG: PKG is installed, or an installed package Provides that name
# (on newer Ubuntu a name such as dnsutils is only a virtual/transitional name).
pkg_present() {
	dpkg-query -W -f='${Status}' "$1" 2>/dev/null | grep -Eq '^(install|hold) ok installed$' && return 0
	dpkg-query -W -f='${Status}\t${Provides}\n' 2>/dev/null | awk -F'\t' -v want="$1" '
		$1 ~ /^(install|hold) ok installed$/ {
			n = split($2, a, /, */)
			for (i = 1; i <= n; i++) { sub(/[ \t]*\(.*$/, "", a[i]); if (a[i] == want) { found = 1; exit } }
		}
		END { exit found ? 0 : 1 }'
}
# tool_present PKG: a diagnostics package whose command is on the host although no installed package carries
# that name (Ubuntu moved dig to a package of another name; once the old transitional name is removed, a host
# with a working dig has no package called dnsutils and none that Provides it).
tool_present() {
	local cmd
	case "$1" in
	dnsutils) cmd=dig ;;
	iputils-ping) cmd=ping ;;
	mtr-tiny) cmd=mtr ;;
	traceroute) cmd=traceroute ;;
	tcpdump) cmd=tcpdump ;;
	*) return 1 ;;
	esac
	command -v "$cmd" >/dev/null 2>&1
}
HOST_PKGS=(mariadb-server chrony iproute2 ca-certificates curl frr nftables rsyslog cloud-guest-utils iputils-ping traceroute mtr-tiny dnsutils tcpdump)

if [ "$OFFLINE" -eq 1 ]; then
	step "Checking the host services (offline: no package source is used)"
	for pkg in "${HOST_PKGS[@]}"; do
		pkg_present "$pkg" || tool_present "$pkg" || die "--offline needs $pkg installed already"
	done
else
	step "Installing host services (MariaDB, chrony, FRR)"
	run apt_update
	run "${APT[@]}" install "${HOST_PKGS[@]}"
fi
run systemctl enable --now mariadb.service chrony.service rsyslog.service

# The host's metrics: prometheus-node-exporter on the loopback address only. EasyManager reads it itself and feeds it to the
# core's Prometheus through the core's API (no port is opened). It is optional: an offline upgrade of a host that has it not
# goes on without, and EasyManager's own host is then left out of the cluster's metrics.
if [ "$OFFLINE" -eq 0 ]; then
	"${APT[@]}" install prometheus-node-exporter >>"$LOG" 2>&1 ||
		echo "warning: prometheus-node-exporter could not be installed; this host's metrics are not shown" >&2
fi
if dpkg -s prometheus-node-exporter >/dev/null 2>&1; then
	if ! grep -qs -- '--web.listen-address=127.0.0.1:9100' /etc/default/prometheus-node-exporter; then
		cat >/etc/default/prometheus-node-exporter <<'EOF'
# Written by the EasyManager installer: loopback only. EasyManager reads it and feeds the core's Prometheus.
ARGS="--web.listen-address=127.0.0.1:9100"
EOF
		run systemctl restart prometheus-node-exporter.service
	fi
	run systemctl enable --now prometheus-node-exporter.service
fi

# FRR carries EasyManager's L3 network (OSPF only: ospfd on, the other daemons
# off). It is installed on every host so the web UI can switch L3 on later; it
# has no configuration until the network is applied. FRR is restarted, never
# reloaded, and only when the daemons file changed.
if [ -f /etc/frr/daemons ] && grep -q '^ospfd=no' /etc/frr/daemons; then
	run sed -i 's/^ospfd=no/ospfd=yes/' /etc/frr/daemons
	run systemctl restart frr
fi
run systemctl enable frr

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
run install -m 0644 "$HERE"/packaging/systemd/*.service "$HERE"/packaging/systemd/*.path /etc/systemd/system/
run install -d -m 0750 -o root -g easymanager /etc/easymanager
run install -d -m 0700 /etc/easymanager/credentials
run install -d -m 0750 -o easymanager -g easymanager /var/lib/easymanager
if [ -n "$ANSWERS" ]; then
	# The setup token hash goes where the (unprivileged) API reads it.
	step "Leaving the preseeded setup token hash for the API"
	answers_install_secrets "$ANSWERS" /var/lib/easymanager easymanager:easymanager || die "could not leave the preseeded setup token hash for the API"
fi
# The network helper: the API and the helper meet in the first directory; the
# second one is the helper's alone (what it restores from).
run install -d -m 0750 -o easymanager -g easymanager /var/lib/easymanager/network
run install -d -m 0700 -o root -g root /var/lib/easymanager-net
# The release-push upgrade: the release store (verified uploads), the trusted release keys, the request directory the
# API and the root helper meet in, and the helper's own state (the previous release, the safety backup).
run install -d -m 0750 -o easymanager -g easymanager /var/lib/easymanager/releases
run install -d -m 0770 -o root -g easymanager /var/lib/easymanager/hostjobs
run install -d -m 0700 -o root -g root /var/lib/easymanager/upgrade
# The diagnostics' captures and bundles: written by the root helper, read by the API's group.
run install -d -m 0750 -o root -g easymanager /var/lib/easymanager/diag
run install -d -m 0750 -o root -g easymanager /etc/easymanager/release-keys.d
# High availability: the API and the root helper meet here (request, progress,
# the join code of a node that is added).
run install -d -m 0750 -o easymanager -g easymanager /var/lib/easymanager/ha
# The OS settings API: the root helper keeps the settings models and the rollback snapshots here; the API reads them.
run install -d -m 0755 /var/lib/easymanager/os
# The API reads the journal (GET /logs) without privileges.
getent group systemd-journal >/dev/null && { id -nG easymanager | tr ' ' '\n' | grep -qx systemd-journal || run usermod -aG systemd-journal easymanager; }
# The API reads OSPF's state from vtysh without privileges.
if getent group frrvty >/dev/null; then
	id -nG easymanager | tr ' ' '\n' | grep -qx frrvty || run usermod -aG frrvty easymanager
fi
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

# --l3: write the network section and apply it (no confirm: the installer runs
# at the console or over SSH on management). The new configuration is checked
# with the renderer before it replaces the old one.
if [ "$L3" -eq 1 ]; then
	step "Giving EasyManager its L3 network (transit $T_IF, service $SVC)"
	nets=""
	IFS=, read -r -a _nets <<<"$SVC_NETS"
	for n in "${_nets[@]}"; do nets="$nets    - ${n// /}"$'\n'; done
	block="network:
  mode: l3
  transit:
    interface: $T_IF
    address: $T_ADDR
    gateway: $T_GW
    mtu: $T_MTU
  service_address: $SVC
  service_networks:
$nets  ospf:
    area: $AREA"
	# everything but an earlier network: section (a top-level key runs until the next one)
	awk '/^network:/ {skip=1; next} skip && /^[^[:space:]#]/ {skip=0} !skip' "$CONF" >"$CONF.new"
	printf '\n%s\n' "$block" >>"$CONF.new"
	chown root:easymanager "$CONF.new" && chmod 0640 "$CONF.new"
	if ! /usr/bin/easymanagerctl -config "$CONF.new" network render >>"$LOG" 2>&1; then
		/usr/bin/easymanagerctl -config "$CONF.new" network render 2>&1 | tail -n 5 >&2 || true
		rm -f "$CONF.new"
		die "the L3 settings are not valid (nothing was changed)"
	fi
	cp -p "$CONF" "$CONF.pre-l3" && mv "$CONF.new" "$CONF"
	# --adopt: take over an FRR or networkd file this host had (kept as <file>.pre-kit)
	run /usr/bin/easymanagerctl -config "$CONF" network apply --adopt --no-confirm
fi

run systemctl daemon-reload
run systemctl enable easymanager-api.service easymanager-network.path easymanager-ha-request.path easymanager-upgrade.path easymanager-hostjob-guard.service
# reset-failed: a path unit that hit a start limit stays failed (and deaf) until it is reset
systemctl reset-failed easymanager-upgrade.service easymanager-upgrade.path easymanager-network.service easymanager-network.path easymanager-ha-request.service easymanager-ha-request.path >>"$LOG" 2>&1 || true
run systemctl restart easymanager-network.path easymanager-ha-request.path easymanager-upgrade.path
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
if [ -f /etc/easymanager/node.yaml ]; then
	echo "  This node is part of a pair. Its HA controller keeps running the version it started with:"
	echo "  restart it (systemctl restart easymanager-ha) one node at a time with the pair in maintenance mode"
	echo "  (docs/guides/high-availability.md, Upgrading)."
fi
token=/var/lib/easymanager/setup-token
if [ "$JOIN" -eq 1 ]; then
	rm -f "$token"
	echo
	echo "  ${bold}Join code${reset} (valid 15 minutes, works once; make another with"
	echo "  runuser -u easymanager -- easymanagerctl ha join-code):"
	runuser -u easymanager -- /usr/bin/easymanagerctl -config "$CONF" ha join-code || die "could not make a join code (see journalctl -u easymanager-api)"
	echo
	echo "  On the active node: System > High Availability > Add Second Node, with this node's"
	echo "  management address ${listen%:*}, the code, this node's transit and loopback addresses"
	echo "  and the upstream router. This node needs no administrator: its users come from the active node."
elif [ -s /var/lib/easymanager/setup-token.sha256 ]; then
	echo "  Setup token: preseeded by the answer file (only its hash is on this node)."
elif [ -s "$token" ]; then
	echo "  Setup token (enter it in the web UI to create the first administrator):"
	echo "           $(cat "$token")"
	echo "  It is also in $token and is removed once the administrator exists."
fi
echo "  The browser warns about the certificate until you trust the appliance CA:"
echo "  download it from System > Certificate after signing in."
if ! grep -Eq '^[[:space:]]*mode:[[:space:]]*l3' "$CONF"; then
	echo "  Network: management only. For its own routed (L3) network use System > Network, or re-run:"
	echo "           sudo ./install.sh --l3 --transit-if IF --transit CIDR --gateway IP --service IP/32"
else
	echo "  Network: L3 (see System > Network for the OSPF neighbours and the routes learned)."
fi
echo "  Install log: $LOG"
echo "  Next: sign in, then Cluster > Adopt to read an existing cluster through its packet core."
