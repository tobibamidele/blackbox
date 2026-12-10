package e2e

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tobibamidele/blackbox/internal/config"
	"github.com/tobibamidele/blackbox/internal/httpapi"
)

// TestServesBuiltWebApp covers the single-container deployment: the API serves the built app at /,
// falls back to index.html for client-side routes, and keeps /v1 JSON-only.
func TestServesBuiltWebApp(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "index.html"), "<!doctype html><title>BLACKBOX</title><div id=root></div>")
	writeFile(t, filepath.Join(dir, "assets", "app-abc123.js"), "console.log('blackbox')")

	srv := &httpapi.Server{WebDir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RatePerMin: 100000, Burst: 1000}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()

	expect := func(path string, want int, contains string) (http.Header, string) {
		t.Helper()
		resp, err := http.Get(api.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		body := string(b)
		if resp.StatusCode != want {
			t.Fatalf("GET %s: status %d, want %d: %s", path, resp.StatusCode, want, body)
		}
		if contains != "" && !strings.Contains(body, contains) {
			t.Fatalf("GET %s: body does not contain %q: %s", path, contains, body)
		}
		return resp.Header, body
	}

	expect("/", 200, "BLACKBOX")
	header, _ := expect("/assets/app-abc123.js", 200, "console.log")
	if got := header.Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Errorf("hashed asset Cache-Control = %q, want immutable", got)
	}
	// Client-side routes render the app shell, not a 404.
	expect("/i/abc123", 200, "BLACKBOX")
	expect("/pool/So11111111111111111111111111111111111111112", 200, "BLACKBOX")
	// API paths always stay JSON, including unknown ones.
	expect("/v1/no-such-route", 404, `"not_found"`)
	// Traversal attempts either redirect to a cleaned path or fall back to the shell, never a host file.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.URL.Path = "/../../etc/passwd"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code == http.StatusTemporaryRedirect || rec.Code == http.StatusPermanentRedirect {
		loc := rec.Header().Get("Location")
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", loc, nil))
	}
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "BLACKBOX") {
		t.Fatalf("traversal: status %d body %s, want the app shell", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "root:") {
		t.Fatal("path traversal served /etc/passwd")
	}

	// Without a built app the API is JSON-only, as before.
	bare := httptest.NewServer((&httpapi.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RatePerMin: 100000, Burst: 1000}).Handler())
	defer bare.Close()
	resp, err := http.Get(bare.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 404 || !strings.Contains(string(b), `"not_found"`) {
		t.Fatalf("API-only GET /: status %d body %s, want 404 JSON", resp.StatusCode, b)
	}
}

// TestConfigPrefersPlatformPort covers Brimble-style platforms that assign PORT and route to it.
func TestConfigPrefersPlatformPort(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/blackbox?sslmode=disable")
	t.Setenv("HTTP_ADDR", ":8080")
	t.Setenv("PORT", "4321")
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":4321" {
		t.Errorf("HTTPAddr = %q, want :4321 (PORT wins)", c.HTTPAddr)
	}

	t.Setenv("PORT", "") // same as unset for our lookup
	c, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want :8080 from HTTP_ADDR", c.HTTPAddr)
	}
	if c.WebDir != "web/dist" {
		t.Errorf("WebDir = %q, want the web/dist default", c.WebDir)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
