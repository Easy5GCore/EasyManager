package api

// The UI certificate: the EasyManager CA, a certificate issued from it, or one
// uploaded (System > Certificate).

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

// TLSState is the UI certificate and the EasyManager CA.
type TLSState struct {
	Certificate tlsutil.CertInfo `json:"certificate"`
	CA          tlsutil.CertInfo `json:"ca"`
	// Suggested names for a new certificate: the hostname and the host's addresses.
	SuggestedNames []string `json:"suggested_names"`
	SuggestedIPs   []string `json:"suggested_ips"`
	// Staged is a certificate made ahead of its use (POST /system/tls/stage), not served yet.
	Staged *tlsutil.Staged `json:"staged,omitempty" required:"false" doc:"A staged certificate: its key is announced as next_spki and served only after POST /system/tls/activate"`
}

func (s *Server) registerTLS() {
	tags := []string{"system"}

	tlsState := func(_ context.Context) (*TLSState, error) {
		if s.d.TLS == nil {
			return nil, huma.Error409Conflict("the UI is served without TLS (http.insecure)")
		}
		ci, err := s.d.TLS.Info()
		if err != nil {
			return nil, err
		}
		_, ca, err := s.d.TLS.CA()
		if err != nil {
			return nil, err
		}
		out := &TLSState{Certificate: ci, CA: ca, SuggestedNames: []string{}, SuggestedIPs: []string{}}
		if st, err := s.d.TLS.Staged(); err == nil {
			out.Staged = st
		}
		h := readHost()
		if h.Hostname != "" {
			out.SuggestedNames = append(out.SuggestedNames, h.Hostname)
		}
		for _, ifc := range h.Interfaces {
			for _, a := range ifc.Addresses {
				ip, _, err := net.ParseCIDR(a)
				if err == nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
					out.SuggestedIPs = append(out.SuggestedIPs, ip.String())
				}
			}
		}
		return out, nil
	}
	huma.Register(s.api, huma.Operation{OperationID: "getTLS", Method: http.MethodGet, Path: "/system/tls", Summary: "The UI's TLS certificate and the EasyManager CA", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			st, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *st}, nil
		})

	type issueIn struct {
		Body struct {
			DNSNames []string `json:"dns_names"`
			IPs      []string `json:"ips"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "issueTLS", Method: http.MethodPost, Path: "/system/tls/issue",
		Summary: "Replace the UI certificate with one from the EasyManager CA (served immediately, no restart)", Tags: tags},
		func(ctx context.Context, in *issueIn) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			var names []string
			for _, n := range in.Body.DNSNames {
				if n = strings.TrimSpace(n); n != "" {
					if !validDNSName(n) {
						return nil, huma.Error422UnprocessableEntity(n + " is not a valid DNS name")
					}
					names = append(names, n)
				}
			}
			var ips []net.IP
			for _, x := range in.Body.IPs {
				if x = strings.TrimSpace(x); x != "" {
					ip := net.ParseIP(x)
					if ip == nil {
						return nil, huma.Error422UnprocessableEntity(x + " is not an IP address")
					}
					ips = append(ips, ip)
				}
			}
			ci, err := s.d.TLS.Issue(names, ips)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "tls.issue", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.issue", TargetType: "certificate", TargetID: ci.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"dns_names": ci.DNSNames, "ips": ci.IPs, "not_after": ci.NotAfter}})
			st, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *st}, nil
		})

	type uploadIn struct {
		Body struct {
			Certificate string `json:"certificate" doc:"PEM: the server certificate, then any intermediates"`
			Key         string `json:"key" doc:"PEM private key; stored on the host only, never returned"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "uploadTLS", Method: http.MethodPut, Path: "/system/tls",
		Summary: "Install your own certificate and key (checked, then served immediately)", Tags: tags},
		func(ctx context.Context, in *uploadIn) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			ci, err := s.d.TLS.Upload([]byte(in.Body.Certificate), []byte(in.Body.Key))
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "tls.upload", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.upload", TargetType: "certificate", TargetID: ci.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"subject": ci.Subject, "issuer": ci.Issuer, "not_after": ci.NotAfter}})
			st, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *st}, nil
		})

	type stageIn struct {
		Body struct {
			Source      string   `json:"source" enum:"issue,upload" doc:"issue: a new key and a certificate from the appliance CA; upload: your own certificate and key"`
			DNSNames    []string `json:"dns_names,omitempty" required:"false" doc:"For issue: the names (empty: those of the served certificate)"`
			IPs         []string `json:"ips,omitempty" required:"false" doc:"For issue: the addresses (empty: those of the served certificate)"`
			Certificate string   `json:"certificate,omitempty" required:"false" doc:"For upload: PEM, the server certificate, then any intermediates"`
			Key         string   `json:"key,omitempty" required:"false" doc:"For upload: PEM private key; stored on the host only, never returned"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "stageTLS", Method: http.MethodPost, Path: "/system/tls/stage", DefaultStatus: http.StatusCreated,
		Summary: "Make the next certificate and key ahead of use (not served until activated)",
		Description: "A deliberate key change is made in two steps so nobody that pins this node loses it: stage makes the next key and certificate and answers " +
			"{next_spki, next_fingerprint} over the old, trusted connection; GET /owner/nodes shows next_spki, the owner records it and acknowledges it " +
			"(POST /owner/pins/ack); POST /system/tls/activate then serves it. The automatic renewal never changes the key.", Tags: tags},
		func(ctx context.Context, in *stageIn) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			var st *tlsutil.Staged
			var err error
			switch in.Body.Source {
			case "upload":
				st, err = s.d.TLS.StageUpload([]byte(in.Body.Certificate), []byte(in.Body.Key))
			default:
				var names []string
				for _, n := range in.Body.DNSNames {
					if n = strings.TrimSpace(n); n != "" {
						if !validDNSName(n) {
							return nil, huma.Error422UnprocessableEntity(n + " is not a valid DNS name")
						}
						names = append(names, n)
					}
				}
				var ips []net.IP
				for _, x := range in.Body.IPs {
					if x = strings.TrimSpace(x); x != "" {
						ip := net.ParseIP(x)
						if ip == nil {
							return nil, huma.Error422UnprocessableEntity(x + " is not an IP address")
						}
						ips = append(ips, ip)
					}
				}
				st, err = s.d.TLS.StageIssue(names, ips)
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "tls.stage", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.stage", TargetType: "certificate", TargetID: st.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"source": st.Source, "next_spki": st.SPKI, "key_changed": st.KeyChanged}})
			out, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "discardStagedTLS", Method: http.MethodDelete, Path: "/system/tls/stage",
		Summary: "Drop the staged certificate", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body TLSState }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			if err := s.d.TLS.Discard(); err != nil {
				return nil, err
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.stage_discard", TargetType: "certificate", Result: audit.ResultSuccess})
			out, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TLSState }{Body: *out}, nil
		})

	type activateIn struct {
		Body struct {
			SPKI  string `json:"spki" doc:"The staged key's SPKI (next_spki): a guard against activating another stage than the one the owner acknowledged"`
			Force bool   `json:"force,omitempty" required:"false" doc:"Switch although the owner has not acknowledged the staged key: it stops trusting this node until it pins it again"`
		}
	}
	type activateOut struct {
		TLSState
		Warnings []string `json:"warnings" doc:"Who was left without the new pin (a forced switch)"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "activateTLS", Method: http.MethodPost, Path: "/system/tls/activate",
		Summary: "Serve the staged certificate (after the owner acknowledged its key, or with force)",
		Description: "Refused with 409 tls.not_acknowledged while the owner has not acknowledged the staged key (POST /owner/pins/ack), unless force is set; " +
			"a forced switch answers a warning. Served immediately, no restart. Pinners accept the old or the new key until they have seen the new one; " +
			"after that the old key is refused.", Tags: tags},
		func(ctx context.Context, in *activateIn) (*struct{ Body activateOut }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			ci, missing, err := s.d.TLS.Activate(in.Body.SPKI, in.Body.Force, s.pinnersRequired(ctx))
			var na *tlsutil.NotAckedError
			switch {
			case errors.As(err, &na):
				return nil, problem(http.StatusConflict, "tls.not_acknowledged", err.Error())
			case errors.Is(err, tlsutil.ErrNotStaged):
				return nil, problem(http.StatusConflict, "tls.not_staged", err.Error())
			case errors.Is(err, tlsutil.ErrStageMismatch):
				return nil, huma.Error422UnprocessableEntity(err.Error())
			case err != nil:
				s.auditWrite(ctx, audit.Entry{Action: "tls.activate", TargetType: "certificate", Result: audit.ResultFailure, Error: err.Error()})
				return nil, err
			}
			warn := []string{}
			for _, m := range missing {
				warn = append(warn, m+" has not acknowledged the new key and stops trusting this node until it pins it again")
			}
			s.auditWrite(ctx, audit.Entry{Action: "tls.activate", TargetType: "certificate", TargetID: ci.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"spki": ci.SPKI, "forced": in.Body.Force, "unacknowledged": missing}})
			out, err := tlsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body activateOut }{Body: activateOut{TLSState: *out, Warnings: warn}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "downloadCA", Method: http.MethodGet, Path: "/system/tls/ca.pem",
		Summary: "The EasyManager CA certificate, to install as trusted in browsers", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			pemBytes, _, err := s.d.TLS.CA()
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "application/x-pem-file")
				hc.SetHeader("Content-Disposition", `attachment; filename="easymanager-ca.pem"`)
				_, _ = hc.BodyWriter().Write(pemBytes)
			}}, nil
		})
}

func validDNSName(n string) bool {
	if len(n) > 253 {
		return false
	}
	n = strings.TrimPrefix(n, "*.")
	for _, l := range strings.Split(n, ".") {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return false
		}
		for _, c := range l {
			if !(c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				return false
			}
		}
	}
	return true
}

// pinnersRequired are the pinners whose acknowledgement a key change waits
// for. Nothing pins EasyManager's own certificate by key: the pair's nodes
// verify each other against the EasyManager CA, and people use a browser.
func (s *Server) pinnersRequired(context.Context) []string { return nil }
