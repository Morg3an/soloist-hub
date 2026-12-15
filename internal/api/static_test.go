package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStatic(t *testing.T) {
	e := newEnv(t)
	e.s.cfg.Web = fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>hub</title>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	}
	e.h = e.s.Handler()

	for _, c := range []struct {
		path  string
		want  int
		cache string
	}{
		{"/", http.StatusOK, "no-store"},
		{"/assets/app.js", http.StatusOK, "public, max-age=31536000, immutable"},
		{"/assets/", http.StatusNotFound, ""},     // no directory listing
		{"/api/v1/nope", http.StatusNotFound, ""}, // unknown API paths don't get the app
		{"/missing.js", http.StatusNotFound, ""},
	} {
		w := e.do(call{method: "GET", path: c.path})
		expect(t, w, c.want)
		if c.cache != "" && w.Header().Get("Cache-Control") != c.cache {
			t.Errorf("%s: Cache-Control %q, want %q", c.path, w.Header().Get("Cache-Control"), c.cache)
		}
		if w.Header().Get("Content-Security-Policy") != csp {
			t.Errorf("%s: no CSP", c.path)
		}
	}
	expect(t, e.do(call{method: "GET", path: "/", host: "evil.example:8443"}), http.StatusMisdirectedRequest)

	got429 := false
	for range 100 {
		if w := e.do(call{method: "GET", path: "/"}); w.Code == http.StatusTooManyRequests {
			got429 = w.Header().Get("Retry-After") != ""
			break
		}
	}
	if !got429 {
		t.Fatal("never rate-limited with Retry-After")
	}
	log, err := e.db.AuditLog(context.Background(), 1000, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range log {
		if strings.HasPrefix(a.Action, "GET /") && !strings.HasPrefix(a.Action, "GET /api/") {
			t.Fatalf("static file audited: %+v", a)
		}
	}

	e.s.cfg.Web = fstest.MapFS{} // before the first web build
	e.h = e.s.Handler()
	// another IP: the loopback bucket is empty now
	expect(t, e.do(call{method: "GET", path: "/", from: lan}), http.StatusNotFound)
}
