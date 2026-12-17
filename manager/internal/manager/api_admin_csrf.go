package manager

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"
)

// adminCSRFRenewer is implemented by AdminAuthService.
// It allows HTTP tests to inject a controlled fake.
type adminCSRFRenewer interface {
	RenewCSRF(
		context.Context,
		string,
		time.Time,
	) (string, error)
}

type adminCSRFResponse struct {
	CSRFToken string `json:"csrf_token"`
}

// newAdminCSRFHandler renews the CSRF token belonging
// to an existing administrator session.
//
// The request must be a same-origin HTTPS POST with
// exactly one validly formatted session cookie.
//
// No request body is permitted.
//
// This handler is registered alongside the login and session routes.
func newAdminCSRFHandler(
	logger *log.Logger,
	auth adminCSRFRenewer,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		setAdminSessionResponseHeaders(w)

		if logger == nil ||
			auth == nil ||
			clock == nil {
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

		// The endpoint accepts an empty POST only.
		// Explicitly reject bodies of known or unknown
		// length and chunked transfer encoding.
		if r.ContentLength != 0 ||
			len(r.TransferEncoding) != 0 {
			writeAPIError(
				w,
				http.StatusBadRequest,
				"unexpected_body",
				"request body not allowed",
			)
			return
		}

		sessionToken, err := readAdminSessionCookie(r)

		if err != nil {
			writeAPIError(
				w,
				http.StatusUnauthorized,
				"unauthorized",
				"unauthorized",
			)
			return
		}

		newToken, err := auth.RenewCSRF(
			r.Context(),
			sessionToken,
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
			// Never log credentials or raw tokens.
			logger.Print(
				"administrator CSRF renewal: internal error",
			)

			writeAPIError(
				w,
				http.StatusInternalServerError,
				"internal_error",
				"internal server error",
			)
			return
		}

		// Fail closed if a broken implementation
		// returns a malformed CSRF token.
		if _, err := decodeAdminToken(newToken); err != nil {
			logger.Print(
				"administrator CSRF renewal: invalid token result",
			)

			writeAPIError(
				w,
				http.StatusInternalServerError,
				"internal_error",
				"internal server error",
			)
			return
		}

		// The browser receives only the renewed CSRF
		// token. The session token remains exclusively
		// in its Secure, HttpOnly cookie.
		w.Header().Set(
			"Content-Type",
			"application/json",
		)

		w.WriteHeader(http.StatusOK)

		if err := json.NewEncoder(w).Encode(
			adminCSRFResponse{
				CSRFToken: newToken,
			},
		); err != nil {
			logger.Print(
				"administrator CSRF renewal: response encoding failed",
			)
		}
	})
}
