package component

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"
)

var (
	//go:embed base.css
	baseCSS []byte
	//go:embed feed.css
	feedCSS []byte
	//go:embed meters.css
	metersCSS []byte
	//go:embed actions.css
	actionsCSS []byte
	//go:embed matches.css
	matchesCSS []byte
	//go:embed options.css
	optionsCSS []byte
)

var (
	stylesBundle = bytes.Join([][]byte{baseCSS, feedCSS, metersCSS, actionsCSS, matchesCSS, optionsCSS}, []byte("\n"))
	stylesETag   = func() string {
		sum := sha256.Sum256(stylesBundle)
		return `"` + hex.EncodeToString(sum[:8]) + `"`
	}()
)

// StylesHandler serves the bundled component stylesheets with ETag revalidation.
func StylesHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", stylesETag)
		if r.Header.Get("If-None-Match") == stylesETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(stylesBundle)
	})
}
