package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func buildSite(t *testing.T) *StaticSite {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><div id=root>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "index-abc123.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	site := NewStaticSite(dir)
	if site == nil {
		t.Fatal("expected a site")
	}
	return site
}

func TestMissingBuildIsNotAnError(t *testing.T) {
	// The normal state in development: Vite serves the app and the platform
	// should not pretend to.
	if NewStaticSite(filepath.Join(t.TempDir(), "nope")) != nil {
		t.Error("a missing build directory should yield no site")
	}
}

func TestARealFileIsServed(t *testing.T) {
	site := buildSite(t)
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/index-abc123.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Body.String() != "console.log(1)" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestHashedAssetsAreCachedForeverAndTheShellIsNot(t *testing.T) {
	// A deploy must not leave people on a stale shell, and hashed assets must
	// not be re-fetched on every load.
	site := buildSite(t)

	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/index-abc123.js", nil))
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("asset Cache-Control = %q", got)
	}

	rec = httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("shell Cache-Control = %q", got)
	}
}

func TestAClientRouteServesTheShell(t *testing.T) {
	// Without this, a reload on a deep link 404s.
	site := buildSite(t)
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/backtests/bt-123", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want the SPA shell", rec.Code)
	}
	if rec.Body.String() == "" {
		t.Error("no shell served")
	}
}

func TestUnknownAPIRoutesStay404(t *testing.T) {
	// An unknown /api/ path must be a clean 404, not an HTML page that a
	// fetch() will fail to parse with a confusing error.
	site := buildSite(t)
	for _, path := range []string{"/api/nope", "/api/backtests/x/y/z"} {
		rec := httptest.NewRecorder()
		site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s returned %d, want 404", path, rec.Code)
		}
	}
}

func TestDirectoryTraversalIsRefused(t *testing.T) {
	site := buildSite(t)
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/../../../etc/passwd", nil))
	// Cleaned to /etc/passwd, which is not in the build, so it falls through to
	// the shell rather than escaping the directory.
	if rec.Code != http.StatusOK || rec.Body.String() != "<!doctype html><div id=root>" {
		t.Errorf("traversal was not contained: %d %q", rec.Code, rec.Body.String())
	}
}
