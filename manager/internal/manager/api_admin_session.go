package manager

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

const adminCSRFHeaderName = "X-CSRF-Token"

type adminSessionAuthenticator interface {
	Authenticate(
		context.Context,
		string,
		time.Time,
	) (storage.AdminSession, error)

	AuthenticateWithCSRF(
		context.Context,
		string,
		string,
		time.Time,
	) (storage.AdminSession, error)

	Logout(
		context.Context,
		string,
		time.Time,
	) error
}

type adminSessionResponse struct {
	Authenticated bool      `json:"authenticated"`
	ExpiresAt     time.Time `json:"expires_at"`
}

func setAdminSessionResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Vary", "Cookie")
}

// readAdminSessionCookie rejects absent, malformed or
// ambiguous cookies. Duplicate names are not accepted.
func readAdminSessionCookie(
	r *http.Request,
) (string, error) {
	if r == nil {
		return "", ErrAdminInvalidSession
	}

	var token string
	count := 0

	for _, cookie := range r.Cookies() {
		if cookie.Name != adminSessionCookieName {
			continue
		}

		count++
		token = cookie.Value
	}

	if count != 1 {
		return "", ErrAdminInvalidSession
	}

	if _, err := decodeAdminToken(token); err != nil {
		return "", ErrAdminInvalidSession
	}

	return token, nil
}

// newAdminSessionHandler checks an existing administrator
// session. It does not return any raw session or CSRF token.
func newAdminSessionHandler(
	logger *log.Logger,
	auth adminSessionAuthenticator,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		setAdminSessionResponseHeaders(w)

		if logger == nil || auth == nil || clock == nil {
			writeAPIError(
				w,
				http.StatusServiceUnavailable,
				"authentication_unavailable",
				"administrator authentication unavailable",
			)
			return
		}

		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeAPIError(
				w,
				http.StatusMethodNotAllowed,
				"method_not_allowed",
				"method not allowed",
			)
			return
		}

		// Administrator session validation must use
		// direct HTTPS. Never trust forwarded headers.
		if r.TLS == nil || r.Host == "" {
			writeAPIError(
				w,
				http.StatusForbidden,
				"invalid_transport",
				"valid HTTPS request required",
			)
			return
		}

		token, err := readAdminSessionCookie(r)
		if err != nil {
			writeAPIError(
				w,
				http.StatusUnauthorized,
				"unauthorized",
				"unauthorized",
			)
			return
		}

		session, err := auth.Authenticate(
			r.Context(),
			token,
			clock(),
		)

		if errors.Is(err, ErrAdminInvalidSession) {
			writeAPIError(
				w,
				http.StatusUnauthorized,
				"unauthorized",
				"unauthorized",
			)
			return
		}

		if err != nil {
			logger.Print(
				"administrator session: validation failed",
			)
			writeAPIError(
				w,
				http.StatusInternalServerError,
				"internal_error",
				"internal server error",
			)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		if err := json.NewEncoder(w).Encode(
			adminSessionResponse{
				Authenticated: true,
				ExpiresAt:     session.ExpiresAt,
			},
		); err != nil {
			logger.Print(
				"administrator session: encode failed",
			)
		}
	})
}

// newAdminLogoutHandler requires a valid session,
// a same-origin HTTPS request and its matching CSRF token.
//
// The server-side session is revoked before the browser
// cookie is cleared.
func newAdminLogoutHandler(
	logger *log.Logger,
	auth adminSessionAuthenticator,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		setAdminSessionResponseHeaders(w)

		if logger == nil || auth == nil || clock == nil {
			writeAPIError(
				w,
				http.StatusServiceUnavailable,
				"authentication_unavailable",
				"administrator authentication unavailable",
			)
			return
		}

		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeAPIError(
				w,
				http.StatusMethodNotAllowed,
				"method_not_allowed",
				"method not allowed",
			)
			return
		}

		if !adminRequestSameOrigin(r) {
			writeAPIError(
				w,
				http.StatusForbidden,
				"invalid_origin",
				"request origin not allowed",
			)
			return
		}

		token, err := readAdminSessionCookie(r)
		if err != nil {
			writeAPIError(
				w,
				http.StatusUnauthorized,
				"unauthorized",
				"unauthorized",
			)
			return
		}

		csrfValues := r.Header.Values(adminCSRFHeaderName)

		if len(csrfValues) != 1 ||
			csrfValues[0] == "" {
			writeAPIError(
				w,
				http.StatusForbidden,
				"invalid_csrf",
				"invalid CSRF token",
			)
			return
		}

		now := clock()

		_, err = auth.AuthenticateWithCSRF(
			r.Context(),
			token,
			csrfValues[0],
			now,
		)

		switch {
		case errors.Is(err, ErrAdminInvalidSession):
			writeAPIError(
				w,
				http.StatusUnauthorized,
				"unauthorized",
				"unauthorized",
			)
			return

		case errors.Is(err, ErrAdminInvalidCSRF):
			writeAPIError(
				w,
				http.StatusForbidden,
				"invalid_csrf",
				"invalid CSRF token",
			)
			return

		case err != nil:
			logger.Print(
				"administrator logout: validation failed",
			)
			writeAPIError(
				w,
				http.StatusInternalServerError,
				"internal_error",
				"internal server error",
			)
			return
		}

		if err := auth.Logout(
			r.Context(),
			token,
			now,
		); err != nil {
			logger.Print(
				"administrator logout: revocation failed",
			)
			writeAPIError(
				w,
				http.StatusInternalServerError,
				"internal_error",
				"internal server error",
			)
			return
		}

		http.SetCookie(w, expiredAdminSessionCookie())
		w.WriteHeader(http.StatusNoContent)
	})
}
