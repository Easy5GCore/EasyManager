package fleet

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/clusterbackup"
)

// An all-single-node cluster: every pair has one node, a. The backup resolves each owned product to node a, and the
// ePDG part for node b is skipped with a reason (a skip, not a failure: the backup of the rest goes on).
func TestBackupResolveAllSingleNodeCluster(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	f := newFakeCore(t)
	f.set(singleFixture(), 200)
	adopt(t, s, f)

	fp := f.fingerprint()
	s.mu.Lock()
	s.owners["core"] = &ownState{product: "core", token: "tok-core", nodeURL: f.srv.URL, nodePin: fp}
	s.owners["ims"] = &ownState{product: "ims", token: "tok-ims"}
	s.owners["dns"] = &ownState{product: "dns", token: "tok-dns"}
	s.owners["epdg-a"] = &ownState{product: "epdg-a", token: "tok-epdg", nodeURL: f.srv.URL, nodePin: fp}
	s.learned["core-a"] = learnedNode{base: f.srv.URL, pin: fp}
	s.learned["ims-a"] = learnedNode{base: f.srv.URL, pin: fp}
	s.learned["dns-a"] = learnedNode{base: f.srv.URL, pin: fp}
	s.mu.Unlock()

	for _, kind := range []string{"core", "ims", "dns", "epdg-a"} {
		cl, tgt, err := s.BackupResolve(ctx, kind)
		if err != nil || cl == nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if tgt.Node != "a" {
			t.Errorf("%s: a single-node pair resolves to node a, got %q", kind, tgt.Node)
		}
		if tgt.Hostname == "" {
			t.Errorf("%s: the node's hostname is filled in", kind)
		}
	}

	// the second ePDG node does not exist: skipped, with the reason
	_, tgt, err := s.BackupResolve(ctx, "epdg-b")
	var skip *clusterbackup.SkipError
	if !errors.As(err, &skip) {
		t.Fatalf("epdg-b is a skip, got %v", err)
	}
	if !strings.Contains(skip.Reason, "node B is not in the cluster") {
		t.Errorf("the skip reason: %q", skip.Reason)
	}
	if tgt.Node != "b" {
		t.Errorf("the skipped target names node b: %+v", tgt)
	}

	// a product EasyManager does not own is a skip too
	s.mu.Lock()
	delete(s.owners, "ims")
	s.mu.Unlock()
	if _, _, err := s.BackupResolve(ctx, "ims"); !errors.As(err, &skip) || !strings.Contains(skip.Reason, "does not own") {
		t.Errorf("an unowned product is skipped: %v", err)
	}
	var ie *InputError
	if _, _, err := s.BackupResolve(ctx, "nope"); !errors.As(err, &ie) {
		t.Errorf("an unknown part is an input error: %v", err)
	}
}
