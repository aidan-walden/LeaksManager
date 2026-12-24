package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func newUploads(t *testing.T) (http.Handler, string) {
	t.Helper()
	static := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(static, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("local.db", "secret")
	write("uploads/songs/a.mp3", "0123456789")
	write("uploads/songs/#1 50%?.FLAC", "odd name")
	write("uploads/songs/page.html", "<script>")
	write("uploads/artwork/cover.webp", "image")

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	return assetMiddleware(static, &stagedUploads{}, &droppedFiles{})(next), static
}

func do(h http.Handler, method, target string, header http.Header) *http.Response {
	r := httptest.NewRequest(method, target, nil)
	for key, values := range header {
		r.Header[key] = values
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result()
}

func body(t *testing.T, res *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUploadsServesFilesWithTheirType(t *testing.T) {
	h, _ := newUploads(t)
	for target, want := range map[string]struct{ contentType, body string }{
		"/uploads/songs/a.mp3":                {"audio/mpeg", "0123456789"},
		"/uploads/songs/%231%2050%25%3F.FLAC": {"audio/flac", "odd name"},
		"/uploads/artwork/cover.webp":         {"image/webp", "image"},
		"/uploads/songs/page.html":            {"application/octet-stream", "<script>"},
		"/uploads/artwork/../songs/a.mp3":     {"audio/mpeg", "0123456789"},
	} {
		res := do(h, http.MethodGet, target, nil)
		if res.StatusCode != http.StatusOK || body(t, res) != want.body {
			t.Errorf("%s: status %d or wrong body", target, res.StatusCode)
		}
		if got := res.Header.Get("Content-Type"); got != want.contentType {
			t.Errorf("%s: Content-Type %q, want %q", target, got, want.contentType)
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing nosniff", target)
		}
	}
}

func TestUploadsRefusesEverythingElse(t *testing.T) {
	h, _ := newUploads(t)
	for _, target := range []string{
		"/uploads/",
		"/uploads/songs",
		"/uploads/songs/",
		"/uploads/songs/missing.mp3",
		"/uploads/../local.db",
		"/uploads/songs/../../local.db",
		"/uploads/%2e%2e/local.db",
		"/uploads/%2e%2e%2flocal.db",
		"/uploads/..%5clocal.db",
		"/uploads/%252e%252e/local.db",
		"/uploads//../../../etc/passwd",
		"/uploads/songs/a.mp3%00",
	} {
		if res := do(h, http.MethodGet, target, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", target, res.StatusCode)
		}
	}
}

func TestUploadsMethods(t *testing.T) {
	h, _ := newUploads(t)
	res := do(h, http.MethodHead, "/uploads/songs/a.mp3", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Length") != "10" || body(t, res) != "" {
		t.Errorf("HEAD: status %d, length %q", res.StatusCode, res.Header.Get("Content-Length"))
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		if res := do(h, method, "/uploads/songs/a.mp3", nil); res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s: status %d, want 405", method, res.StatusCode)
		}
	}
}

func TestUploadsRanges(t *testing.T) {
	h, _ := newUploads(t)
	for rng, want := range map[string]struct {
		status      int
		body, bytes string
	}{
		"bytes=2-4":   {http.StatusPartialContent, "234", "bytes 2-4/10"},
		"bytes=7-":    {http.StatusPartialContent, "789", "bytes 7-9/10"},
		"bytes=-2":    {http.StatusPartialContent, "89", "bytes 8-9/10"},
		"bytes=50-60": {http.StatusRequestedRangeNotSatisfiable, "", "bytes */10"},
	} {
		res := do(h, http.MethodGet, "/uploads/songs/a.mp3", http.Header{"Range": {rng}})
		if res.StatusCode != want.status || res.Header.Get("Content-Range") != want.bytes {
			t.Errorf("%s: status %d, range %q", rng, res.StatusCode, res.Header.Get("Content-Range"))
		}
		if got := body(t, res); want.body != "" && got != want.body {
			t.Errorf("%s: body %q, want %q", rng, got, want.body)
		}
	}
}

func TestMiddlewarePassesOtherPathsOnWithThePolicy(t *testing.T) {
	h, _ := newUploads(t)
	for _, target := range []string{"/", "/songs/", "/uploads", "/uploadsx/a.mp3", "/_app/start.js"} {
		res := do(h, http.MethodGet, target, nil)
		if res.StatusCode != http.StatusTeapot {
			t.Errorf("%s: status %d, want it passed on", target, res.StatusCode)
		}
		if got := res.Header.Get("Content-Security-Policy") != ""; got != packaged {
			t.Errorf("%s: policy sent = %v, want %v", target, got, packaged)
		}
	}
}

func TestSPAFallbackServesIndexForRoutes(t *testing.T) {
	var got string
	h := spaFallback(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.URL.Path }))
	for target, want := range map[string]string{
		"/":              "/",
		"/songs/":        "/",
		"/albums":        "/",
		"/_app/start.js": "/_app/start.js",
	} {
		if do(h, http.MethodGet, target, nil); got != want {
			t.Errorf("%s served %s, want %s", target, got, want)
		}
	}
}
