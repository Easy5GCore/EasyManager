package api

// The other node of the pair was re-addressed and tells this node its new management address, so that this node's
// node file (peer.management) follows. It comes over the pair link (ha0), a WireGuard tunnel that only the peer's key
// can use, so the address it comes from is the proof: the request is accepted only from the peer's pair-link address.
// Nothing else authenticates it, and the answer reveals nothing. The node file is root's, so the change is a root job.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/oshost"
	"github.com/Easy5GCore/EasyManager/internal/peeraddr"
)

// haPeerAddress handles a peer's announcement; remote is the address it came from.
func (s *Server) haPeerAddress(ctx context.Context, remote string, in peeraddr.Announcement) (peeraddr.AnnouncementResult, error) {
	if s.d.HA == nil || s.d.OS == nil {
		return peeraddr.AnnouncementResult{}, s.haUnavailable()
	}
	n, err := s.d.HA.node()
	if err != nil {
		return peeraddr.AnnouncementResult{}, problem(http.StatusServiceUnavailable, "ha.unavailable", err.Error())
	}
	if n == nil {
		return peeraddr.AnnouncementResult{}, problem(http.StatusConflict, "ha.single", "this node is not part of a pair")
	}
	from, err := netip.ParseAddr(remote)
	if err != nil || from.Unmap() != n.Peer.Link {
		return peeraddr.AnnouncementResult{}, problem(http.StatusForbidden, "", "only the other node of the pair, over the pair link, may tell this node its address")
	}
	addr, err := in.Validate(*n)
	if err != nil {
		return peeraddr.AnnouncementResult{}, problem(http.StatusUnprocessableEntity, "ha.invalid", err.Error())
	}
	if addr == n.Peer.Management {
		return peeraddr.AnnouncementResult{State: "current"}, nil
	}
	actor := hostjob.Actor{Type: "system", ID: "node-" + in.Node, Via: "pair-link"}
	j, err := s.d.OS.Queue(oshost.KindPeerAddr, oshost.PeerAddrArgs{Node: in.Node, Management: addr.String()}, actor, "peer-address-"+addr.String())
	if err != nil {
		code := http.StatusServiceUnavailable // another job is running: the peer tries again
		if errors.Is(err, hostjob.ErrConflict) {
			code = http.StatusConflict
		}
		return peeraddr.AnnouncementResult{}, problem(code, "ha.busy", err.Error())
	}
	s.auditWrite(ctx, audit.Entry{Action: "ha.peer_address", TargetType: "ha", TargetID: in.Node, Result: audit.ResultSuccess,
		Details: map[string]any{"node": in.Node, "management": addr.String(), "job": j.Request.ID}, Actor: audit.Actor{Type: "peer", Name: in.Node, IP: remote}})
	return peeraddr.AnnouncementResult{State: "queued", Job: j.Request.ID}, nil
}

func (s *Server) registerHAPeerAddress(tags []string) {
	type in struct{ Body peeraddr.Announcement }
	huma.Register(s.api, huma.Operation{OperationID: "haPeerAddress", Method: http.MethodPost, Path: "/ha/peer-address", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary:     "The other node of the pair tells this node its new management address (public: the pair link authenticates it)",
		Description: "Sent by a node after its management address changed. Accepted only from the other node's pair-link address, which only the pair's WireGuard key can use. A root job then rewrites peer.management in this node's node file."},
		func(ctx context.Context, i *in) (*struct{ Body peeraddr.AnnouncementResult }, error) {
			r, err := s.haPeerAddress(ctx, clientIP(ctx), i.Body)
			if err != nil {
				return nil, err
			}
			return &struct{ Body peeraddr.AnnouncementResult }{Body: r}, nil
		})
}

// standbyPeerAddress is the same route on the standby node.
func (s *Server) standbyPeerAddress(r interface {
	Post(pattern string, h http.HandlerFunc)
}, writeJSON func(http.ResponseWriter, int, any)) {
	r.Post("/api/v1/ha/peer-address", func(w http.ResponseWriter, req *http.Request) {
		var in peeraddr.Announcement
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4096)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, problem(http.StatusBadRequest, "", err.Error()))
			return
		}
		out, err := s.haPeerAddress(req.Context(), clientIP(req.Context()), in)
		if err != nil {
			var p *ProblemDetails
			code := http.StatusInternalServerError
			if errors.As(err, &p) {
				code = p.Status
			}
			writeJSON(w, code, err)
			return
		}
		writeJSON(w, http.StatusAccepted, out)
	})
}
