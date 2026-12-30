# The single console

EasyManager shows each product's own web UI inside its shell, the way vCenter manages ESXi: anything a
product's UI can do, EasyManager can do, and a page added to a product appears in EasyManager by itself.

| Sidebar group | Comes from |
|---|---|
| Packet Core | the core's own pages, `/p/core/...` |
| IMS | EasyIMS's own pages, `/p/ims/...`, and, in its System section, EasyManager's own **MMTel Server** page: install, upgrade or roll back the MMTel daemon alone, on both nodes (see [Upgrades](upgrades.md#the-mmtel-server-alone)) |
| DNS | EasyDNS's own pages, `/p/dns/...`, opened with its own owner SSO once EasyManager owns it, through the core before |
| ePDG | the ePDG has no web UI of its own: EasyManager's own ePDG pages over the kit's management API, in the same second-column menu as the other products: Monitoring (Overview with Make Active, Subscribers, Sessions, Data Plane, Logs), Configuration (ePDG Settings, AAA Settings, Site Settings, Certificates), System (Services, Backups, High Availability, Upgrade) |

Requires [ownership](ownership.md) of the product (EasyDNS: of EasyDNS itself, or of the core while the core owns
EasyDNS; the ePDG: of the node).

## The proxy

`/p/{core|ims|dns}[-{a|b}]/*` forwards HTTP and websockets to the product node over its pinned
certificate, with `X-Forwarded-Prefix: /p/<segment>` and `X-Easy-Embed: 1`. Without a node letter the
pair's active node answers; `-a` and `-b` name a node (System, Logs and Services pages are per node).

- It needs a browser session. A write needs EasyManager's CSRF token, or the browser's statement that
  it is a same-origin request (`Sec-Fetch-Site: same-origin`, or an `Origin` equal to the host); a
  websocket must come from the same origin.
- The product's `Set-Cookie` never reaches the browser: the session is kept on the server per
  (EasyManager session, product, node) and dropped when the EasyManager session ends or idles 45 minutes.
- A missing or expired product session (or a 401) is made with the owner SSO: `POST /api/v1/owner/sso
  {user, display_name, role, return_to}` on the node itself returns a relative `/sso?ticket=...`, which
  EasyManager redeems itself and retries once. The other node of a pair is learned from the owned
  product's `GET /api/v1/owner/nodes` (both nodes with their certificate fingerprints), read over the
  pinned connection to the claimed node after the claim and whenever a node is unknown; for the core the
  pin is also stored as the second core node's, unless the user confirmed another one (that pin is kept
  and the mismatch shown on the Cluster page). Once EasyManager owns EasyDNS
  (see [Ownership](ownership.md)) it uses EasyDNS's own `/owner/sso` and learns the second node from the core's
  `GET /api/v1/easydns`; until then EasyDNS goes through the core's
  `POST /api/v1/owner/dns/sso {..., node}`, which names the DNS node and its fingerprint. A node is
  accepted only at an address of its own pair.
- Redirects stay on the proxy and never leave for another host; framing is limited to EasyManager
  (`frame-ancestors 'self'`); bodies are limited to 64 MiB and a node must start answering within 30 s.

## Navigation

The sidebar and the page's side list come from `GET /api/v1/ui/nav` of each product (cached, refreshed
when the window gets focus; items the user's role lacks are hidden). `/c/<product>/<path>` shows the page
in an iframe; the product reports its route with `postMessage` (`{source:"easy-app", type:"ready" | "route"
| "auth", path, title}`) and is told where to go with `{source:"easymanager", type:"navigate", path}`,
so the address bar, the highlighted item, back and forward and the tab title stay right. Only
same-origin messages from the product's own frame count.
