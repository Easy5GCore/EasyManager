package api

// The UI certificate: the EasyManager CA, a certificate issued from it, or one
// uploaded (System > Certificate).

import (
	"context"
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
