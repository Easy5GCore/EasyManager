---
title: The single console
summary: Opening the packet core's, IMS's and EasyDNS's own pages inside EasyManager, signed in as yourself, and the ePDG group.
order: 5
routes: [/c/epdg, /c/$product, /c/$product/$]
tags: [console, proxy, embed, iframe, SSO, Open, nav, node A, node B, ePDG, Wi-Fi Calling, one console, vCenter]
---

Anything a product's own web UI can do, you can do in EasyManager. The sidebar has a group for each subsystem (**Packet Core**, **IMS**, **DNS**, **ePDG**); a product's group lists its own sections and pages, read from the product itself, so a page added to a product shows up here by itself. Selecting one opens the product's page inside EasyManager, with the product's own sidebar and top bar left out.

## How it works

- EasyManager shows the page through its own reverse proxy at `/p/<product>/<path>`, over the product's **pinned certificate**. Nothing is rebuilt in EasyManager, so nothing drifts from the product.
- You are signed in to the product **as yourself**: EasyManager asks the product for a one-time sign-in (the owner SSO) with your name and your role (admin, operator or viewer map to the same roles there), redeems it on the server and keeps the product's session there. The browser never holds a product cookie, and the product's audit log reads "<you> via EasyManager". When your EasyManager session ends, the product sessions end with it.
- EasyDNS is opened through the packet core, which owns it.
- **No ownership, no page**: a product EasyManager does not own shows why and links to [Adopt and Own](/adopt).

## Navigation

The address bar, the highlighted item, back and forward and the tab's title follow the product page you are on: `/c/ims/wifi` is IMS's Wi-Fi Calling page. A page that belongs to one node (System, Logs, Services, Health) has a **Node A / Node B** switch above it; a pair page always goes to the pair's **active node**, and follows it when the pair switches over. Items your role lacks are hidden. The page's own list of pages (beside it) fits its width to the longest name; drag its edge to resize and collapse it to a rail.

## ePDG

The ePDG has no web UI of its own, so [the ePDG group](/c/epdg) gathers what exists:

- **Overview**: the pair from the cluster view, its floating addresses, each node's health and **Make Active**.
- **Pair (Packet Core)**: the packet core's HA page, where the ePDG pair is drawn and controlled.
- **Wi-Fi Calling (IMS)**: IMS's Wi-Fi Calling page.
- **Host Settings**: the kit's own settings come with deploy.

## See also

- [Take ownership](/docs/cluster/ownership)
