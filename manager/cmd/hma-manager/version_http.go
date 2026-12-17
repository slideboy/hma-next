package main

import (
	"encoding/json"
	"net/http"
)

// newVersionHandler exposes only the compiled Manager's build identifier.
// The response is non-cacheable, so a browser reload after an upgrade
// displays the running binary's version rather than an old value.
func newVersionHandler(version string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Version string `json:"version"`
		}{Version: version})
	})
}
