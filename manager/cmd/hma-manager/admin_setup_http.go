package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hma-next/internal/manager"
	"hma-next/internal/storage"
)

// Setup is deliberately available only until the initial administrator exists.
// This mirrors the established first-user onboarding model; operators must not
// expose an uninitialized Manager to an untrusted network.
type adminSetupHTTP struct{ db *sql.DB }

func (h adminSetupHTTP) required(r *http.Request) (bool, error) {
	var exists bool
	err := h.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM admin_users)").Scan(&exists)
	return !exists, err
}

func (h adminSetupHTTP) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	required, err := h.required(r)
	if err != nil {
		http.Error(w, "setup unavailable", http.StatusServiceUnavailable)
		return
	}
	_ = json.NewEncoder(w).Encode(struct {
		Required bool `json:"setup_required"`
	}{required})
}

func sameHTTPSOrigin(r *http.Request) bool {
	raw := r.Header.Get("Origin")
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == r.Host && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func (h adminSetupHTTP) create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !sameHTTPSOrigin(r) {
		http.Error(w, "origin forbidden", http.StatusForbidden)
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return
	}
	required, err := h.required(r)
	if err != nil {
		http.Error(w, "setup unavailable", http.StatusServiceUnavailable)
		return
	}
	if !required {
		http.Error(w, "already initialized", http.StatusConflict)
		return
	}
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Confirm  string `json:"confirm_password"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	if !initAdminUsernamePattern.MatchString(input.Username) || input.Password != input.Confirm {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	hash, err := manager.HashAdminPassword(input.Password)
	if err != nil {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		http.Error(w, "setup unavailable", http.StatusServiceUnavailable)
		return
	}
	now := time.Now().UTC()
	user := storage.AdminUser{ID: hex.EncodeToString(id[:]), Username: input.Username, PasswordHash: hash, CreatedAt: now, UpdatedAt: now}
	if err := storage.NewAdminUserStore(h.db).CreateInitialAdministrator(r.Context(), user); err != nil {
		if errors.Is(err, storage.ErrAdminBootstrapAlreadyInitialized) {
			http.Error(w, "already initialized", http.StatusConflict)
			return
		}
		http.Error(w, "setup unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusCreated)
}
