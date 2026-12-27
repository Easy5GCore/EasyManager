package api

// The cluster support bundle (Batch 7a): POST /diag/cluster-bundle starts one job that has every node of the cluster
// (EasyManager itself, the core, EasyIMS, EasyDNS and ePDG nodes) build its own support bundle through its API, and packs
// the downloaded bundles into one archive with a manifest. The nodes are reached as the forwarders reach them: a
// product node with EasyManager's owner token (a standby through the standby scope), an ePDG node through its node client.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/diag"

	"github.com/Easy5GCore/EasyManager/internal/audit"
	"github.com/Easy5GCore/EasyManager/internal/auth"
	"github.com/Easy5GCore/EasyManager/internal/clusterdiag"
	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

// bundleCaller sends one request to a node's API and returns the raw response.
type bundleCaller func(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error)

// remoteDiag is a node reached through a caller.
type remoteDiag struct{ call bundleCaller }

func (n *remoteDiag) check(resp *http.Response, what string) error {
	if resp.StatusCode/100 == 2 {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var p struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(b, &p)
	if p.Detail == "" {
		p.Detail = strings.TrimSpace(string(b))
	}
	if len(p.Detail) > 300 {
		p.Detail = p.Detail[:300]
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusServiceUnavailable {
		p.Detail += " (does this node run a version with the diagnostics API?)"
	}
	return fmt.Errorf("%s: the node answered %d: %s", what, resp.StatusCode, p.Detail)
}

func (n *remoteDiag) Start(ctx context.Context, a clusterdiag.Args) (string, error) {
	body, _ := json.Marshal(diag.BundleArgs{JournalLines: a.JournalLines, NoJournal: a.NoJournal, MaxMB: a.MaxMB, Note: a.Note})
	resp, err := n.call(ctx, http.MethodPost, "/api/v1/support/bundle", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", skipOr(err)
	}
	defer resp.Body.Close()
	if err := n.check(resp, "starting the bundle"); err != nil {
		return "", err
	}
	var j struct {
		JobID string `json:"job_id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&j); err != nil || j.JobID == "" {
		return "", errors.New("the node did not answer with a job")
	}
	return j.JobID, nil
}

func (n *remoteDiag) State(ctx context.Context, id string) (string, string, error) {
	resp, err := n.call(ctx, http.MethodGet, "/api/v1/diag/jobs/"+id, "", nil)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if err := n.check(resp, "reading the bundle job"); err != nil {
		return "", "", err
	}
	var j struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&j); err != nil {
		return "", "", err
	}
	return j.State, j.Error, nil
}

func (n *remoteDiag) Fetch(ctx context.Context, id string) (string, io.ReadCloser, error) {
	resp, err := n.call(ctx, http.MethodGet, "/api/v1/support/bundle/"+id, "", nil)
	if err != nil {
		return "", nil, err
	}
	if err := n.check(resp, "downloading the bundle"); err != nil {
		resp.Body.Close()
		return "", nil, err
	}
	name := "support-bundle.tar.gz"
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		name = params["filename"]
	}
	return name, resp.Body, nil
}

func (n *remoteDiag) Delete(ctx context.Context, id string) error {
	resp, err := n.call(ctx, http.MethodDelete, "/api/v1/support/bundle/"+id, "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return nil
}

// skipOr turns "not owned" and "not claimed" into a left-out node.
func skipOr(err error) error {
	var no *fleet.NotOwnedError
	switch {
	case errors.As(err, &no):
		return &clusterdiag.SkipError{Reason: err.Error()}
	case errors.Is(err, fleet.ErrEpdgNodeNotOwned), errors.Is(err, fleet.ErrNotAdopted):
		return &clusterdiag.SkipError{Reason: err.Error()}
	}
	return err
}

// localDiag is EasyManager's own node: its diagnostics, with no HTTP in between.
type localDiag struct {
	s   *Server
	ctx context.Context
}

func (n *localDiag) Start(ctx context.Context, a clusterdiag.Args) (string, error) {
	m, err := n.s.diag()
	if err != nil {
		return "", err
	}
	j, err := m.Submit(ctx, diag.KindBundle, diag.BundleArgs{JournalLines: a.JournalLines, NoJournal: a.NoJournal, MaxMB: a.MaxMB, Note: a.Note}, n.s.diagActor(n.ctx), "")
	if err != nil {
		return "", err
	}
	return j.Request.ID, nil
}

func (n *localDiag) State(_ context.Context, id string) (string, string, error) {
	j, err := n.s.d.Diag.Job(id)
	if err != nil {
		return "", "", err
	}
	return string(j.State.Status), j.State.Error, nil
}

type fileBody struct{ *os.File }

func (n *localDiag) Fetch(_ context.Context, id string) (string, io.ReadCloser, error) {
	f, err := n.s.d.Diag.Open(id)
	if err != nil {
		return "", nil, err
	}
	fh, err := os.Open(f.Path)
	if err != nil {
		return "", nil, err
	}
	return f.Name, fileBody{fh}, nil
}

func (n *localDiag) Delete(ctx context.Context, id string) error {
	_, err := n.s.d.Diag.Submit(ctx, diag.KindPurge, diag.PurgeArgs{Kind: "bundle", ID: id}, n.s.diagActor(n.ctx), "")
	return err
}

// clusterDiagNodes lists the cluster's nodes for the bundle: EasyManager, then every stored node of the pairs.
func (s *Server) ClusterDiagNodes(ctx context.Context) ([]clusterdiag.Candidate, error) {
	return s.clusterDiagNodes(ctx)
}

func (s *Server) clusterDiagNodes(ctx context.Context) ([]clusterdiag.Candidate, error) {
	out := []clusterdiag.Candidate{}
	if s.d.Diag != nil {
		out = append(out, clusterdiag.Candidate{Key: "manager", Title: "EasyManager", Node: &localDiag{s: s, ctx: ctx}})
	} else {
		out = append(out, clusterdiag.Candidate{Key: "manager", Title: "EasyManager", Skip: "the diagnostics are not configured on this node"})
	}
	if s.d.Fleet == nil {
		return out, nil
	}
	v, err := s.d.Fleet.View(ctx)
	if err != nil {
		if errors.Is(err, fleet.ErrNotAdopted) {
			return out, nil
		}
		return nil, err
	}
	if !v.Adopted {
		return out, nil
	}
	titles := map[string]string{"core": "Packet Core", "ims": "EasyIMS", "epdg": "ePDG", "dns": "EasyDNS"}
	for _, kind := range []string{"core", "ims", "epdg", "dns"} {
		for _, p := range v.Pairs {
			if p.Kind != kind || p.State == "absent" {
				continue
			}
			for _, n := range p.Nodes {
				c := clusterdiag.Candidate{Key: kind + "-" + n.Letter, Title: titles[kind] + " Node " + strings.ToUpper(n.Letter)}
				c.Node = &remoteDiag{call: s.nodeCaller(kind, n.Letter)}
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// nodeCaller reaches one node: a product node with EasyManager's owner token (a standby through its scope), an ePDG
// node through its node client.
func (s *Server) nodeCaller(kind, letter string) bundleCaller {
	return func(ctx context.Context, method, path, ct string, body io.Reader) (*http.Response, error) {
		if kind == "epdg" {
			return s.d.Fleet.EpdgStream(ctx, letter, method, path, "", ct, body)
		}
		seg := kind + "-" + letter
		t, err := s.d.Fleet.ConsoleTarget(ctx, seg)
		if err != nil {
			return nil, err
		}
		if t.Standby {
			return s.d.Fleet.StandbyStream(ctx, kind, letter, method, path, "", ct, body)
		}
		fw := s.productForwarder()
		if fw == nil {
			return nil, errors.New("the cluster service is not running")
		}
		resp, _, err := fw.ProductStream(ctx, seg, method, path, "", ct, -1, body)
		return resp, err
	}
}

// ClusterBundle is a finished cluster support bundle.
type ClusterBundle = clusterdiag.BundleManifest

type clusterBundleIn struct {
	Body clusterdiag.Args
}

// ClusterBundleStarted is the answer to POST /diag/cluster-bundle.
type ClusterBundleStarted struct {
	ID    string `json:"id" doc:"The bundle's id: GET /diag/cluster-bundles/{id} downloads it once the job succeeded"`
	JobID uint64 `json:"job_id" doc:"The job to follow (GET /jobs/{id}, or the Jobs page)"`
}

type clusterBundleID struct {
	ID string `path:"id" pattern:"^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}$"`
}

func (s *Server) clusterDiag() (*clusterdiag.Service, error) {
	if s.d.ClusterDiag == nil {
		return nil, problem(http.StatusServiceUnavailable, "diag.unavailable", "the cluster support bundle is not configured on this node")
	}
	return s.d.ClusterDiag, nil
}

func (s *Server) registerClusterDiag() {
	tags := []string{"diagnostics"}
	huma.Register(s.api, huma.Operation{OperationID: "startClusterSupportBundle", Method: http.MethodPost, Path: "/diag/cluster-bundle", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary:     "Build one support bundle of the whole cluster (a job)",
		Description: "Has every node (EasyManager, the core, EasyIMS, EasyDNS and ePDG nodes, both of each pair) build its own support bundle through its API, one node after the other, and packs them into one tar.gz with a manifest (its last member). A node that is not owned, not reachable or fails is left out and the bundle ends partial and says why. The newest five are kept. Audited as support.cluster_bundle. Needs diag.run."},
		func(ctx context.Context, in *clusterBundleIn) (*struct{ Body ClusterBundleStarted }, error) {
			p, err := require(ctx, auth.PermDiagRun)
			if err != nil {
				return nil, err
			}
			svc, err := s.clusterDiag()
			if err != nil {
				return nil, err
			}
			id, jobID, err := svc.Start(ctx, in.Body, p.UserID)
			s.auditWrite(ctx, audit.Entry{Action: "support.cluster_bundle", TargetType: "diag", TargetID: id, Result: diagResult(err), Error: diagErrText(err)})
			if err != nil {
				if errors.Is(err, clusterdiag.ErrBusy) {
					return nil, problem(http.StatusConflict, "diag.busy", err.Error())
				}
				return nil, s.internal(err)
			}
			return &struct{ Body ClusterBundleStarted }{Body: ClusterBundleStarted{ID: id, JobID: jobID}}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "listClusterSupportBundles", Method: http.MethodGet, Path: "/diag/cluster-bundles", Tags: tags,
		Summary:     "The finished cluster support bundles, newest first",
		Description: "Each with its manifest: which nodes are in it and which were left out and why. Needs diag.run."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ClusterBundle }, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			svc, err := s.clusterDiag()
			if err != nil {
				return nil, err
			}
			l, err := svc.List()
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []ClusterBundle }{Body: l}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "downloadClusterSupportBundle", Method: http.MethodGet, Path: "/diag/cluster-bundles/{id}", Tags: tags,
		Summary:     "Download a cluster support bundle (tar.gz)",
		Description: "Audited as support.cluster_bundle.download. Needs diag.run.", Responses: diagFileResponse},
		func(ctx context.Context, in *clusterBundleID) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			svc, err := s.clusterDiag()
			if err != nil {
				return nil, err
			}
			f, m, err := svc.Open(in.ID)
			s.auditWrite(ctx, audit.Entry{Action: "support.cluster_bundle.download", TargetType: "diag", TargetID: in.ID, Result: diagResult(err), Error: diagErrText(err)})
			if err != nil {
				if errors.Is(err, clusterdiag.ErrNotFound) {
					return nil, huma.Error404NotFound(err.Error())
				}
				return nil, s.internal(err)
			}
			st, _ := f.Stat()
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				defer f.Close()
				hc.SetHeader("Content-Type", "application/gzip")
				hc.SetHeader("Content-Disposition", `attachment; filename="easycore-cluster-support-`+m.ID+`.tar.gz"`)
				if st != nil {
					hc.SetHeader("Content-Length", strconv.FormatInt(st.Size(), 10))
				}
				hc.SetHeader("Cache-Control", "no-store")
				_, _ = io.Copy(hc.BodyWriter(), f)
			}}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "deleteClusterSupportBundle", Method: http.MethodDelete, Path: "/diag/cluster-bundles/{id}", Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary:     "Delete a cluster support bundle",
		Description: "Audited as support.cluster_bundle.delete. Needs diag.run."},
		func(ctx context.Context, in *clusterBundleID) (*struct{}, error) {
			if _, err := require(ctx, auth.PermDiagRun); err != nil {
				return nil, err
			}
			svc, err := s.clusterDiag()
			if err != nil {
				return nil, err
			}
			err = svc.Delete(in.ID)
			s.auditWrite(ctx, audit.Entry{Action: "support.cluster_bundle.delete", TargetType: "diag", TargetID: in.ID, Result: diagResult(err), Error: diagErrText(err)})
			if errors.Is(err, clusterdiag.ErrNotFound) {
				return nil, huma.Error404NotFound(err.Error())
			}
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{}{}, nil
		})
}
