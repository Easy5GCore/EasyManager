#!/usr/bin/env bash
# Makes systemd-coredump the host's core handler, with size caps. Run as root
# by the installer (and dev-deploy); safe to run again.
#
# A daemon's core can be hundreds of MB (MariaDB with a large buffer pool, for one).
# Ubuntu's default handler, apport, keeps them in
# /var/lib/apport/coredump without a total cap and without a journal entry
# EasyManager can read. systemd-coredump records every crash in the journal
# (unit, signal, executable): the UI counts them per service. Its
# cores are compressed and capped below. Replacing the handler removes
# apport-core-dump-handler only; apport itself stays.
set -euo pipefail
[ "$(id -u)" -eq 0 ] || {
	echo "setup-coredump.sh: run as root" >&2
	exit 1
}
export DEBIAN_FRONTEND=noninteractive
if ! dpkg-query -W -f='${Status}' systemd-coredump 2>/dev/null | grep -q '^install ok installed$'; then
	apt-get -y -q -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold \
		--no-install-recommends install systemd-coredump
fi

conf=/etc/systemd/coredump.conf.d/easymanager.conf
want='# EasyManager (packaging/coredump/setup-coredump.sh): crashes of the appliance
# services are kept compressed, within these caps. A larger process is
# still recorded in the journal, without its core.
[Coredump]
Storage=external
Compress=yes
# Largest process whose core is kept, and largest core file.
ProcessSizeMax=2G
ExternalSizeMax=2G
# The cores together use at most 1 GB, and leave 4 GB free on /var.
MaxUse=1G
KeepFree=4G'
install -d -m 0755 "$(dirname "$conf")"
if [ "$(cat "$conf" 2>/dev/null || true)" != "$want" ]; then
	printf '%s\n' "$want" >"$conf"
	echo "systemd-coredump: caps written to $conf"
fi

# The package sets kernel.core_pattern through sysctl.d; apply it now, so
# the switch from apport does not wait for a reboot.
pattern=$(sed -n 's/^kernel.core_pattern *= *//p' /usr/lib/sysctl.d/*coredump*.conf 2>/dev/null | tail -1)
if [ -n "$pattern" ] && [ "$(cat /proc/sys/kernel/core_pattern)" != "$pattern" ]; then
	sysctl -q -w "kernel.core_pattern=$pattern"
fi
echo "systemd-coredump: core handler $(cat /proc/sys/kernel/core_pattern | cut -d' ' -f1)"
