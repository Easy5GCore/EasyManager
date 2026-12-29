#!/bin/bash
# The systemd units' guards that a regression would only show on a live host.
set -euo pipefail
cd "$(dirname "$0")/.."
fail=0
# easymanager-upgrade.path starts the host job sweep on every change in its directory: a start rate limit on the sweep
# makes the path unit fail for good after a busy upgrade (every later host job then stays queued until a reboot).
u=packaging/systemd/easymanager-upgrade.service
if ! awk '/^\[Unit\]/{s=1;next} /^\[/{s=0} s && /^StartLimitIntervalSec=0$/{f=1} END{exit !f}' "$u"; then
	echo "FAIL: $u needs StartLimitIntervalSec=0 in [Unit]" >&2
	fail=1
fi
# The installer resets a path unit that is stuck in the failed state before it restarts it.
if ! grep -q '^systemctl reset-failed .*easymanager-upgrade.path' packaging/install.sh; then
	echo "FAIL: packaging/install.sh must reset-failed easymanager-upgrade.path" >&2
	fail=1
fi
[ "$fail" = 0 ] && echo "units: ok"
exit "$fail"
