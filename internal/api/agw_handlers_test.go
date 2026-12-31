package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyManager/internal/fleet"
)

func TestPasspointSharedLink(t *testing.T) {
	sh, err := fleet.SharePasspoint("android", "MIME-Version: 1.0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	r := chi.NewRouter()
	r.Get("/passpoint/{token}", s.passpointShared)
	for _, c := range []struct {
		token string
		code  int
		ct    string
	}{{sh.Token, http.StatusOK, "application/x-wifi-config"}, {"nope", http.StatusNotFound, ""}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/passpoint/"+c.token, nil))
		if w.Code != c.code || (c.ct != "" && w.Header().Get("Content-Type") != c.ct) {
			t.Errorf("%s: %d %q", c.token, w.Code, w.Header().Get("Content-Type"))
		}
		if c.code == http.StatusOK && (w.Header().Get("Cache-Control") != "no-store" || w.Body.String() != "MIME-Version: 1.0") {
			t.Errorf("served %q %q", w.Header().Get("Cache-Control"), w.Body.String())
		}
	}
}

func TestAgwErrorsMapToProblems(t *testing.T) {
	s := &Server{}
	for _, c := range []struct {
		err  error
		code int
	}{
		{fleet.ErrAgwNodeNotOwned, http.StatusConflict},
		{fleet.ErrAgwJobRunning, http.StatusConflict},
		{&fleet.AgwError{Status: 409, Code: "config.not_reviewed", Detail: "review again"}, http.StatusConflict},
		{&fleet.AgwError{Status: 503, Code: "twag.down", Detail: "the daemon does not answer"}, 0},
	} {
		got := s.agwErr(c.err)
		var se huma.StatusError
		if !errors.As(got, &se) {
			t.Fatalf("%v: %T", c.err, got)
		}
		if c.code != 0 && se.GetStatus() != c.code {
			t.Errorf("%v: %d, want %d", c.err, se.GetStatus(), c.code)
		}
		if se.GetStatus() < 400 {
			t.Errorf("%v: %d", c.err, se.GetStatus())
		}
	}
}
