package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestTheShellFollowsARebuild(t *testing.T) {
	// A shell cached from startup outlives the content-hashed bundles it names
	// the moment anyone rebuilds into the same directory. The browser then gets
	// a valid page whose every script 404s — a blank screen with nothing useful
	// in the console.
	dir := t.TempDir()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`<html><script src="/assets/index-OLD.js"></script></html>`)

	site := NewStaticSite(dir)
	if site == nil {
		t.Fatal("no site")
	}

	write(`<html><script src="/assets/index-NEW.js"></script></html>`)

	req := httptest.NewRequest("GET", "/some/client/route", nil)
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, req)

	if !strings.Contains(rec.Body.String(), "index-NEW.js") {
		t.Fatalf("served a stale shell: %s", rec.Body.String())
	}
}

func TestTheShellSurvivesTheFileVanishingMidDeploy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.html")
	if err := os.WriteFile(path, []byte("<html>original</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	site := NewStaticSite(dir)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d during a deploy window", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "original") {
		t.Fatal("did not fall back to the shell it started with")
	}
}

func TestAMissingAssetIs404NotTheShell(t *testing.T) {
	// Asset names are content-hashed, so a request for one that is missing
	// means the caller is on a stale shell — never a client route. Answering
	// with HTML makes the browser complain that a script is not valid
	// JavaScript, which points nowhere near the actual problem.
	site := buildSite(t)
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/index-GONE.js", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<div id=root>") {
		t.Fatal("served the HTML shell in answer to a script request")
	}
}
