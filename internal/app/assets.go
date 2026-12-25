package app

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"leaks-manager/internal/storage"
)

const uploadsPrefix = "/" + storage.UploadsRoot + "/"

// contentTypes is explicit because the system MIME table differs between machines.
var contentTypes = map[string]string{
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".mp4":  "audio/mp4",
	".flac": "audio/flac",
	".ogg":  "audio/ogg",
	".oga":  "audio/ogg",
	".opus": "audio/ogg",
	".wav":  "audio/wav",
	".aiff": "audio/aiff",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
}

// contentSecurityPolicy blocks remote content. SvelteKit inlines its start-up script and
// Tailwind its styles, hence 'unsafe-inline'. blob: is for previews of artwork the user
// picked but hasn't saved, and for playing songs, because WebKitGTK's player can't load
// anything from Wails's own URL scheme.
var contentSecurityPolicy = strings.Join([]string{
	"default-src 'self'",
	"script-src 'self' 'unsafe-inline'",
	"style-src 'self' 'unsafe-inline'",
	"img-src 'self' data: blob:",
	"media-src 'self' blob:",
	"font-src 'self' data:",
	"connect-src 'self'",
	"object-src 'none'",
	"frame-src 'none'",
	"base-uri 'self'",
	"form-action 'self'",
}, "; ")

// assetMiddleware runs before the renderer's own files, and before the proxy to Vite in
// development, so uploads work the same way in both.
func assetMiddleware(staticPath string, staged, dropped http.Handler) application.Middleware {
	uploads := uploadsHandler(staticPath)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Vite needs eval and a websocket, so the policy is for production only.
			if packaged {
				w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
			}
			switch {
			case strings.HasPrefix(r.URL.Path, uploadsPrefix):
				uploads.ServeHTTP(w, r)
			case strings.HasPrefix(r.URL.Path, stagedUploadsPrefix):
				staged.ServeHTTP(w, r)
			case strings.HasPrefix(r.URL.Path, droppedFilesPrefix):
				dropped.ServeHTTP(w, r)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

// uploadsHandler serves the files under staticPath/uploads. Everything it refuses looks
// like a missing file.
func uploadsHandler(staticPath string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		fullPath, err := storage.UploadsFilePath(staticPath, r.URL.Path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		file, err := os.Open(fullPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		contentType := contentTypes[strings.ToLower(filepath.Ext(fullPath))]
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "", info.ModTime(), file)
	})
}

// rendererHandler serves the built renderer. Routes such as /songs/ exist only in the
// client-side router, so reloading one has to load index.html.
func rendererHandler(build fs.FS) http.Handler {
	files := application.AssetFileServerFS(build)
	if !packaged {
		return files // Vite has its own fallback
	}
	return spaFallback(files)
}

func spaFallback(files http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Ext(r.URL.Path) == "" {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		files.ServeHTTP(w, r)
	})
}
