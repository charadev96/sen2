package assets

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed main.css htmx.min.js fonts/*
var FS embed.FS

var etags = buildETags()

func buildETags() map[string]string {
	out := make(map[string]string)
	_ = fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		raw, rerr := FS.ReadFile(p)
		if rerr != nil {
			return nil
		}
		sum := sha256.Sum256(raw)
		out[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	return out
}

// Handler serves embedded static assets under /assets/ with strong caching
// headers for fonts and vendored scripts and ETag revalidation for CSS.
func Handler() http.Handler {
	fileServer := http.StripPrefix("/assets/", http.FileServerFS(FS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/assets/")

		if strings.HasPrefix(rel, "fonts/") || rel == "htmx.min.js" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}

		if tag, ok := etags[rel]; ok {
			w.Header().Set("ETag", tag)
			if match := r.Header.Get("If-None-Match"); match == tag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}

		fileServer.ServeHTTP(w, r)
	})
}
