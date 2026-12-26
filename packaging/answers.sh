#!/usr/bin/env bash
# Answer file for the unattended install (install.sh --answers FILE).
#
# A JSON file, written by cloud-init (or any other seed) before install.sh
# runs, so the node installs and comes up configured with no shell. Sourced by
# install.sh, and by its test. The caller sets, before calling anything here:
#   ANS_PRODUCT    the product name (easyopen5gs, easyims, easydns, easymanager)
#   ANS_SUPPORTED  the keys this product reads (space separated)
#   ANS_KEEP       1: do not shred the answer file itself (cloud-init's copies
#                  of it are shredded anyway)
#   ANS_ROOT       a prefix for every path the functions touch (default: none;
#                  the test points it at a temporary root)
#
# Keys (all optional; a key this installer does not know is ignored, a key
# under its own product's block, "<product>": {...}, that it does not know is
# refused; a value in the block wins over the top-level one):
#   listen, port        the web UI's address and port (a flag wins)
#   hostname, timezone  set on the host
#   setup_token_sha256  SHA-256 (hex) of the first-administrator setup token:
#                       POST /setup/admin accepts the token whose hash it is,
#                       and nothing readable is left on the node
#   owner_preseed       {verifier, manager{name,url}, caller_addresses[],
#                       not_after, spec or product?}: claim at birth (the manager keeps
#                       the secret it is the verifier of)
#   release             {path, sha256}: an offline release, checked if present
#   observability       (EasyIMS) false: do not install Prometheus and Grafana
#   l3                  (EasyManager) {transit_if, transit, gateway, service,
#                       mtu, service_networks, ospf_area}
#   join                (EasyManager) true: install as the second node
# Python 3 reads the file (it is on every Ubuntu cloud image); nothing else is
# needed.

ANS_ROOT="${ANS_ROOT:-}"

# answers_py MODE FILE: validates the file and prints, for MODE
#   vars     shell assignments (A_* variables), already quoted;
#   preseed  the preseed file's content (JSON) for the node's API.
# Exit status 2 and a message on stderr for a bad file.
answers_py() {
	python3 -I -c '
import sys, os, json, re, base64, binascii, hashlib, ipaddress, datetime, shlex

mode, path, product, supported, root = sys.argv[1:6]
supported = supported.split()

def fail(msg):
    sys.stderr.write("answers: " + msg + "\n")
    sys.exit(2)

try:
    with open(path, "rb") as f:
        doc = json.load(f)
except (OSError, ValueError) as e:
    fail("%s: %s" % (path, e))
if not isinstance(doc, dict):
    fail("the answer file must be a JSON object")

block = doc.get(product, {})
if not isinstance(block, dict):
    fail("\"%s\" must be an object" % product)
for k in block:
    if k not in supported:
        fail("unknown key \"%s\" under \"%s\" (known: %s)" % (k, product, ", ".join(supported)))
a = {k: v for k, v in doc.items() if k in supported}
a.update(block)

def get(k):
    return a.get(k)

def need(cond, msg):
    if not cond:
        fail(msg)

out = {}
v = get("listen")
if v is not None:
    try:
        ip = ipaddress.ip_address(v)
    except (ValueError, TypeError):
        fail("listen: \"%s\" is not an IP address" % (v,))
    need(not ip.is_unspecified, "listen: listening on all addresses is not allowed")
    out["LISTEN"] = str(ip)
v = get("port")
if v is not None:
    need(isinstance(v, int) and not isinstance(v, bool) and 1 <= v <= 65535, "port: must be a number from 1 to 65535")
    out["PORT"] = str(v)
v = get("hostname")
if v is not None:
    need(isinstance(v, str) and len(v) <= 253 and re.fullmatch(r"[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*", v), "hostname: not a valid host name")
    out["HOSTNAME"] = v
v = get("timezone")
if v is not None:
    need(isinstance(v, str) and re.fullmatch(r"[A-Za-z0-9_+\-]+(/[A-Za-z0-9_+\-]+)*", v), "timezone: not a time zone name")
    need(os.path.isfile(os.path.join(root or "/", "usr/share/zoneinfo", v)), "timezone: \"%s\" is not a known time zone" % v)
    out["TIMEZONE"] = v
v = get("setup_token_sha256")
if v is not None:
    need(isinstance(v, str) and re.fullmatch(r"[0-9a-fA-F]{64}", v), "setup_token_sha256: must be 64 hex digits (the SHA-256 of the token)")
    out["TOKEN_SHA"] = v.lower()
v = get("owner_preseed")
if v is not None:
    need(isinstance(v, dict), "owner_preseed: must be an object")
    spec = v.get("spec", v.get("product", product))
    need(spec == product, "owner_preseed: spec \"%s\" is not this product (%s)" % (spec, product))
    try:
        raw = base64.b64decode(v.get("verifier", "") + "=" * (-len(v.get("verifier", "")) % 4), validate=True)
    except (binascii.Error, TypeError, ValueError):
        raw = b""
    need(len(raw) == 32, "owner_preseed: verifier must be 32 bytes, base64")
    m = v.get("manager")
    need(isinstance(m, dict) and isinstance(m.get("name"), str) and m["name"], "owner_preseed: manager.name is needed")
    need(isinstance(m.get("url", ""), str), "owner_preseed: manager.url must be text")
    ca = v.get("caller_addresses", [])
    need(isinstance(ca, list), "owner_preseed: caller_addresses must be a list")
    for c in ca:
        try:
            ipaddress.ip_network(c, strict=False)
        except (ValueError, TypeError):
            fail("owner_preseed: caller address \"%s\" is not an address or CIDR" % (c,))
    try:
        na = datetime.datetime.fromisoformat(str(v.get("not_after", "")).replace("Z", "+00:00"))
    except ValueError:
        na = None
    need(na is not None and na.tzinfo is not None, "owner_preseed: not_after must be an RFC 3339 time")
    out["HAS_PRESEED"] = "1"
    pre = {"v": int(v.get("v", 1)), "product": product, "verifier": v["verifier"].rstrip("="),
           "manager": {"name": m["name"], **({"url": m["url"]} if m.get("url") else {})}}
    if ca:
        pre["caller_addresses"] = ca
    pre["not_after"] = v["not_after"]
v = get("release")
if v is not None:
    need(isinstance(v, dict) and isinstance(v.get("path"), str) and isinstance(v.get("sha256"), str)
         and re.fullmatch(r"[0-9a-fA-F]{64}", v["sha256"]), "release: needs path and a 64-digit sha256")
    p = os.path.join(root, v["path"].lstrip("/")) if root else v["path"]
    if os.path.isfile(p):
        h = hashlib.sha256()
        with open(p, "rb") as f:
            for chunk in iter(lambda: f.read(1 << 20), b""):
                h.update(chunk)
        need(h.hexdigest() == v["sha256"].lower(), "release: %s does not match its sha256" % v["path"])
    out["RELEASE_PATH"], out["RELEASE_SHA"] = v["path"], v["sha256"].lower()
v = get("observability")
if v is not None:
    need(isinstance(v, bool), "observability: must be true or false")
    out["OBSERVABILITY"] = "1" if v else "0"
v = get("join")
if v is not None:
    if isinstance(v, dict):
        need(not v, "join: a preseeded join secret is not supported by this release; use true")
        v = True
    need(isinstance(v, bool), "join: must be true or false")
    out["JOIN"] = "1" if v else "0"
v = get("l3")
if v is not None:
    need(isinstance(v, dict), "l3: must be an object")
    known = {"transit_if", "transit", "gateway", "service", "mtu", "service_networks", "ospf_area"}
    for k in v:
        need(k in known, "l3: unknown key \"%s\"" % k)
    for k in ("transit_if", "transit", "gateway", "service"):
        need(isinstance(v.get(k), str) and v[k], "l3: %s is needed" % k)
    need(re.fullmatch(r"[A-Za-z0-9_.:-]{1,15}", v["transit_if"]), "l3: transit_if is not an interface name")
    for k in ("transit", "gateway", "service"):
        try:
            ipaddress.ip_interface(v[k])
        except ValueError:
            fail("l3: %s is not an address" % k)
    mtu = v.get("mtu", 0)
    need(isinstance(mtu, int) and not isinstance(mtu, bool) and 0 <= mtu <= 9216, "l3: mtu must be a number")
    nets = v.get("service_networks", [])
    if isinstance(nets, str):
        nets = [n for n in nets.split(",") if n.strip()]
    need(isinstance(nets, list), "l3: service_networks must be a list")
    for n in nets:
        try:
            ipaddress.ip_network(str(n).strip(), strict=False)
        except ValueError:
            fail("l3: service network \"%s\" is not a network" % n)
    area = str(v.get("ospf_area", "0.0.0.0"))
    need(re.fullmatch(r"\d{1,10}|(\d{1,3}\.){3}\d{1,3}", area), "l3: ospf_area is not an area")
    out.update({"L3": "1", "T_IF": v["transit_if"], "T_ADDR": v["transit"], "T_GW": v["gateway"], "SVC": v["service"],
                "T_MTU": str(mtu), "SVC_NETS": ",".join(str(n).strip() for n in nets), "AREA": area})

if mode == "vars":
    for k, val in out.items():
        print("A_%s=%s" % (k, shlex.quote(val)))
elif mode == "preseed":
    need("HAS_PRESEED" in out, "the answer file has no owner_preseed")
    print(json.dumps(pre, indent=2))
' "$1" "$2" "$ANS_PRODUCT" "$ANS_SUPPORTED" "$ANS_ROOT"
}

# answers_load FILE: reads the file into the A_* variables (A_LISTEN, A_PORT,
# A_HOSTNAME, A_TIMEZONE, A_TOKEN_SHA, A_HAS_PRESEED, A_RELEASE_PATH,
# A_RELEASE_SHA, A_OBSERVABILITY, A_JOIN, A_L3 with A_T_IF, A_T_ADDR, A_T_GW,
# A_SVC, A_T_MTU, A_SVC_NETS and A_AREA). Returns 2 for a bad file.
# shellcheck disable=SC2034 # read by install.sh
answers_load() {
	local file="$1" vars
	[ -f "$file" ] || { echo "answers: $file does not exist" >&2; return 2; }
	command -v python3 >/dev/null 2>&1 || { echo "answers: python3 is needed to read the answer file" >&2; return 2; }
	A_LISTEN="" A_PORT="" A_HOSTNAME="" A_TIMEZONE="" A_TOKEN_SHA="" A_HAS_PRESEED=0 A_RELEASE_PATH="" A_RELEASE_SHA=""
	A_OBSERVABILITY="" A_JOIN="" A_L3=0 A_T_IF="" A_T_ADDR="" A_T_GW="" A_SVC="" A_T_MTU="" A_SVC_NETS="" A_AREA=""
	vars=$(answers_py vars "$file") || return 2
	eval "$vars"
}

# answers_apply_host: sets the host name and the time zone, if the answer file
# had them. The installer's step before the packages.
answers_apply_host() {
	if [ -n "$A_HOSTNAME" ]; then
		hostnamectl set-hostname "$A_HOSTNAME" || return 1
		# cloud-init would put the old name back at the next boot.
		if [ -d "$ANS_ROOT/etc/cloud/cloud.cfg.d" ]; then
			printf 'preserve_hostname: true\n' >"$ANS_ROOT/etc/cloud/cloud.cfg.d/99-easycore-hostname.cfg"
		fi
	fi
	if [ -n "$A_TIMEZONE" ]; then
		timedatectl set-timezone "$A_TIMEZONE" || return 1
	fi
}

# answers_install_secrets FILE STATE_DIR OWNER:GROUP: leaves the preseeded
# setup token hash and the owner preseed in the product's state directory (the
# API runs unprivileged and reads, then shreds, them there), then shreds the
# answer file when it carried a preseed and cloud-init's copies of it. Call it
# once the product's user and state directory exist, before the API starts.
answers_install_secrets() {
	local file="$1" state="$2" own="$3" tmp
	if [ -n "$A_TOKEN_SHA" ]; then
		(umask 077 && printf '%s\n' "$A_TOKEN_SHA" >"$ANS_ROOT$state/setup-token.sha256") || return 1
		chown "$own" "$ANS_ROOT$state/setup-token.sha256" || return 1
		chmod 0600 "$ANS_ROOT$state/setup-token.sha256" || return 1
		# A clear token from an earlier start would still open the setup.
		rm -f "$ANS_ROOT$state/setup-token"
	fi
	if [ "$A_HAS_PRESEED" = 1 ]; then
		tmp="$ANS_ROOT$state/.owner-preseed.new"
		(umask 077 && answers_py preseed "$file" >"$tmp") || { answers_shred "$tmp"; return 1; }
		if ! { chown "$own" "$tmp" && chmod 0600 "$tmp" && mv "$tmp" "$ANS_ROOT$state/owner-preseed.json"; }; then
			answers_shred "$tmp"
			return 1
		fi
		[ "${ANS_KEEP:-0}" = 1 ] || answers_shred "$file"
		answers_shred "$ANS_ROOT"/var/lib/cloud/instance/user-data.txt* "$ANS_ROOT"/var/lib/cloud/instance/cloud-config.txt* \
			"$ANS_ROOT"/var/lib/cloud/instances/*/user-data.txt* "$ANS_ROOT"/var/lib/cloud/instances/*/cloud-config.txt*
	fi
}

# answers_shred FILE...: overwrites each existing file with zeros and removes
# it (a name that matches nothing is not an error).
answers_shred() {
	local f
	for f in "$@"; do
		[ -f "$f" ] || [ -L "$f" ] || continue
		if [ -f "$f" ] && [ ! -L "$f" ]; then
			shred -u -z "$f" 2>/dev/null || { : >"$f"; rm -f "$f"; }
		else
			rm -f "$f"
		fi
	done
}
