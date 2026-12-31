//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

// Package ui embeds the pre-built Svelte UI bundle and registers it on the
// REST server under /ui/*. The embedded file system is read-only; no writes
// are ever performed against it.
//
// Build tag: this file is only compiled when the 'rest' build tag is active so
// that non-REST builds (e.g. Wails desktop) do not embed the bundle at all.
package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/rest/internal/stdmethod"
)

//go:embed dist
var bundleFS embed.FS

// RegisterUI attaches the embedded Svelte UI under /ui/* on the given router.
// The default file is index.html; unknown-path requests fall through to
// index.html so client-side routing works.
func RegisterUI(r chi.Router) {
	stdmethod.Handle(r, "/ui/*", Handler())
	r.Get("/ui", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/ui/", http.StatusFound)
	})
}

// Handler returns the embedded Svelte UI as a standalone http.Handler,
// already stripped of its "/ui" mount prefix — the same handler RegisterUI
// mounts at "/ui/*", exposed for callers that register it on a foreign
// router (the unified-API-server module surface, routes_iam.go
// uiMountRouteSpecs) instead of a chi.Router owned by this package. Returns
// a 404-only handler if the embedded bundle cannot be opened (should never
// happen for a build that embeds pkg/api/rest/ui/dist).
func Handler() http.Handler {
	sub, err := fs.Sub(bundleFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.StripPrefix("/ui", spaHandler(sub, fileServer))
}

// Cache policy for the two kinds of file the bundle contains.
//
// THE ENTRY PAGE MUST NEVER BE SERVED STALE. Vite names every asset by its
// content hash (assets/index-Bcp8aNMP.js), so an asset URL is immutable and
// may be cached for as long as a browser likes; index.html is the only file
// whose content changes under a fixed URL, because it is what names the
// current hashes. The embedded FS carries no modification times, so
// http.FileServer sends neither Last-Modified nor ETag, and a browser with
// no cache directive falls back to heuristic caching of index.html — on
// 2026-09-22 the operator's browser kept the previous bundle for hours after
// a deploy and read the new features as missing. no-cache makes the browser
// revalidate the entry page on every load; immutable lets it never re-ask
// for an asset it already holds.
const (
	cacheControlEntry = "no-cache"
	cacheControlAsset = "public, max-age=31536000, immutable"
	assetPrefix       = "assets/"
)

// cacheControlFor returns the Cache-Control value for a bundle path already
// stripped of its leading slash.
func cacheControlFor(clean string) string {
	if strings.HasPrefix(clean, assetPrefix) {
		return cacheControlAsset
	}
	return cacheControlEntry
}

// spaHandler wraps a static file server so that any path that does not match a
// real file in the embedded FS is served as index.html. This allows the
// Svelte hash-based router to handle all client-side routes.
func spaHandler(fsys fs.FS, files http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Trim the leading slash so fs.Stat can resolve relative paths.
		clean := strings.TrimPrefix(r.URL.Path, "/")
		if clean == "" {
			clean = "index.html"
		}
		if _, err := fs.Stat(fsys, clean); err == nil {
			w.Header().Set("Cache-Control", cacheControlFor(clean))
			files.ServeHTTP(w, r)
			return
		}
		// Unknown path — serve index.html and let the Svelte router decide.
		w.Header().Set("Cache-Control", cacheControlEntry)
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/index.html"
		files.ServeHTTP(w, r2)
	})
}
