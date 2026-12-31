package centrallog

import (
	"context"
	"net/http"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// fleetService is what FromFleet uses of *fleet.Service.
type fleetService interface {
	View(ctx context.Context) (*fleet.View, error)
	ProductLogs(ctx context.Context, product, letter, rawQuery string) (int, []byte, error)
	EpdgCall(ctx context.Context, letter, method, path string, in, out any) error
}

// FromFleet is the cluster as the central log sees it, from EasyManager's
// fleet service.
func FromFleet(f fleetService) Fleet { return fleetAdapter{f} }

type fleetAdapter struct{ f fleetService }

func (a fleetAdapter) LogNodes(ctx context.Context) ([]Node, error) {
	v, err := a.f.View(ctx)
	if err != nil {
		return nil, err
	}
	return nodesFromView(v), nil
}

func (a fleetAdapter) ProductLogs(ctx context.Context, product, letter, rawQuery string) (int, []byte, error) {
	return a.f.ProductLogs(ctx, product, letter, rawQuery)
}

// The ePDG node's log shipping (EasyCore-ePDG's management API).
const epdgLogShipPath = "/api/v1/logs/destinations"

func (a fleetAdapter) EpdgLogShip(ctx context.Context, letter string) (oscfg.LogShip, error) {
	var l oscfg.LogShip
	err := a.f.EpdgCall(ctx, letter, http.MethodGet, epdgLogShipPath, nil, &l)
	return l, err
}

func (a fleetAdapter) PutEpdgLogShip(ctx context.Context, letter string, l oscfg.LogShip) error {
	return a.f.EpdgCall(ctx, letter, http.MethodPut, epdgLogShipPath, l, nil)
}

// nodesFromView lists the cluster's nodes with what EasyManager may do with
// them: a core, EasyIMS or EasyDNS node is read when EasyManager owns its
// product; an ePDG node is wired when EasyManager claimed that node.
func nodesFromView(v *fleet.View) []Node {
	if v == nil || !v.Adopted {
		return nil
	}
	own := map[string]fleet.Ownership{}
	for _, o := range v.Ownership {
		own[o.Product] = o
	}
	var out []Node
	for _, p := range v.Pairs {
		if p.State == "absent" || len(p.Nodes) == 0 {
			continue
		}
		o := own[p.Kind]
		for _, n := range p.Nodes {
			if n.Letter != "a" && n.Letter != "b" {
				continue
			}
			node := Node{Product: p.Kind, Letter: n.Letter, Hostname: n.Hostname, Role: n.Role, Management: n.Management}
			for _, a := range []string{n.Management, n.Transit, n.Loopback} {
				if a != "" {
					node.Addresses = append(node.Addresses, a)
				}
			}
			switch p.Kind {
			case ProductEPDG:
				for _, on := range o.Nodes {
					if on.Letter == n.Letter && on.Owned {
						node.Owned = true
					}
				}
				if !node.Owned {
					node.NotOwnedNote = "EasyManager has not claimed this ePDG node: claim it (Cluster > Ownership) so EasyManager can point its log shipping here."
				}
			case "agw":
				// The Wi-Fi gateway kit has no log shipping endpoint (GET/PUT /api/v1/logs/destinations) and no central
				// log API yet: the node is listed, not read. Its Logs page reads the node's journal directly.
				node.NotOwnedNote = "The Wi-Fi gateway kit cannot ship its log yet: read it on the Wi-Fi Gateway's Logs page."
			default:
				node.Owned = o.State == "owned"
				if !node.Owned {
					node.NotOwnedNote = "EasyManager does not own " + productLabel(p.Kind) + ": take it over (Cluster > Ownership) so EasyManager can read its log."
				}
			}
			out = append(out, node)
		}
	}
	return out
}

func productLabel(p string) string {
	switch p {
	case ProductCore:
		return "the packet core"
	case ProductIMS:
		return "EasyIMS"
	case ProductDNS:
		return "EasyDNS"
	case ProductEPDG:
		return "the ePDG"
	case "agw":
		return "the Wi-Fi gateway"
	}
	return p
}
