# Unattended install and claim at birth

Two halves of one flow: EasyManager's own installer takes an answer file (so the VM comes up with no shell), and
EasyManager prepares and claims the nodes it creates (the packet core, EasyIMS, EasyDNS, the ePDG) without an owner
code to read to anyone.

## EasyManager's installer: `--answers FILE`

```sh
sudo ./install.sh --answers /etc/easycore/answers.json
```

A JSON file, written by cloud-init (or any seed) before the installer runs. `--answers` implies `--yes`; a flag on the
command line wins over the same key in the file. The file is read and checked first, so a mistake stops the install
before anything changes. Every key is optional. A top-level key this installer does not know is ignored (the same file
serves every Easy product, so `owner_preseed` is ignored here: EasyManager is not claimed). A key it does not know
inside the block named after the product, `"easymanager": {...}`, is refused, and a value in that block wins.

| Key | Meaning |
|---|---|
| `listen`, `port` | The GUI and API address and port, like `--listen` and `--port`. |
| `hostname`, `timezone` | Set with `hostnamectl` and `timedatectl`; cloud-init is told to keep the host name. |
| `setup_token_sha256` | The SHA-256 (64 hex digits) of the first-administrator setup token. `POST /api/v1/setup/admin` accepts the token whose hash this is; only the hash is on the node (`/var/lib/easymanager/setup-token.sha256`, mode 0600) and the installer prints no token. |
| `release` | `{path, sha256}`: an offline release. If the file is there, its hash is checked. |
| `l3` | The `--l3` flags: `{transit_if, transit, gateway, service, mtu, service_networks, ospf_area}` (see [network.md](network.md)). `transit_if`, `transit`, `gateway` and `service` are needed. |
| `join` | `true` is `--join` (the second node of a pair). A preseeded join secret is not supported yet. |

```json
{
  "listen": "192.0.2.5",
  "hostname": "easymanager-00101-a",
  "timezone": "UTC",
  "setup_token_sha256": "<sha256 of the setup token>",
  "l3": {"transit_if": "ens19", "transit": "198.51.100.2/24", "gateway": "198.51.100.1", "service": "203.0.113.5/32"}
}
```

## Claim at birth: EasyManager prepares a node and claims it

A node EasyManager creates has no certificate yet and nobody to read an owner code to. So EasyManager makes the
one-time secret S itself and keeps it sealed under its key (the secrets table, encrypted with the KEK); the node's seed
carries only a verifier of S (EasyCore-HA's `ownerclaim` preseed mode, v0.5.0).

1. **Make the preseed.** `POST /api/v1/cluster/preseeds` with `{product, node?, address}` (`product` is core, ims, dns
   or epdg with node a or b; `address` is where the node will serve its API, port 8443 by default):

   ```sh
   curl -sk -X POST https://MANAGER:8443/api/v1/cluster/preseeds -H "Authorization: Bearer $TOKEN" \
     -H 'Content-Type: application/json' -d '{"product":"core","address":"192.0.2.30"}'
   ```

   The answer holds `answers.setup_token_sha256` and `answers.owner_preseed` (the verifier, EasyManager's name and
   URL, the addresses the claim must come from (EasyManager's caller addresses), and an expiry of two hours). Put
   both keys into the node's answer file. They hold no secret. EasyManager also keeps a setup token of the node, sealed;
   it is what `POST /setup/admin` on the new node takes. A pending preseed of the same node is replaced.
2. **The node installs** with `install.sh --answers FILE`: the preseed is left where the API reads it and shredded
   with the answer file and cloud-init's copies. On its first start the API turns the preseed into its owner offer,
   bound to the certificate it just made, and shreds the preseed file whatever happens.
3. **EasyManager claims.** Either the node calls back (`POST /api/v1/cluster/own` with
   `{"product":"core","via":"preseed"}`), or EasyManager's poller finds the node answering (every 3 seconds) and claims
   by itself. The claim is the ordinary ownership claim: the hello reply names the node's certificate fingerprint
   inside a MAC only the holder of S can check, so the pin is authenticated without being known in advance, and it is
   stored with the owner token. No cluster has to be adopted first. EasyManager then deletes S.

A claim from an address outside the preseed's caller addresses is refused by the node (`403 owner.caller_not_allowed`)
and does not burn the offer. `GET /api/v1/cluster/preseeds` lists the pending preseeds with the last error and
`DELETE /api/v1/cluster/preseeds/{product}` forgets one (its secret and setup token). A preseed that was not claimed
within two hours expires on both sides.

Adopting a node that already runs needs no preseed: use the owner code (see [Ownership](ownership.md)), or, for a
guest-agent hypervisor path, `easyopen5gsctl owner code --json` (and `easyimsctl`, `easydnsctl`) on the node.
