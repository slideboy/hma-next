package manager

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"
)

const adminLoginMaxBodyBytes = 2048

type adminLoginAuthenticator interface {
	Login(
		context.Context,
		string,
		string,
		time.Time,
	) (AdminLoginResult, error)
}

type adminLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// newAdminLoginHandler accepts same-origin HTTPS login requests.
func newAdminLoginHandler(
	logger *log.Logger,
	auth adminLoginAuthenticator,
	limiter *adminLoginLimiter,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		if logger == nil ||
			auth == nil ||
			limiter == nil ||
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

		mediaType, params, err := mime.ParseMediaType(
			r.Header.Get("Content-Type"),
		)

		if err != nil ||
			mediaType != "application/json" ||
			!validAdminJSONParameters(params) {
			writeAPIError(
				w,
				http.StatusUnsupportedMediaType,
				"unsupported_media_type",
				"application/json required",
			)
			return
		}

		now := clock()

		release, allowed := limiter.Acquire(
			r.RemoteAddr,
			now,
		)

		if !allowed {
			writeAPIError(
				w,
				http.StatusTooManyRequests,
				"rate_limited",
				"too many login attempts",
			)
			return
		}

		defer release()

		if r.ContentLength > adminLoginMaxBodyBytes {
			writeAPIError(
				w,
				http.StatusRequestEntityTooLarge,
				"request_too_large",
				"login request too large",
			)
			return
		}

		r.Body = http.MaxBytesReader(
			w,
			r.Body,
			adminLoginMaxBodyBytes,
		)
		defer r.Body.Close()

		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()

		var input adminLoginRequest

		if err := decoder.Decode(&input); err != nil {
			writeAdminLoginJSONError(w, err)
			return
		}

		// Reject trailing JSON values or extra data.
		var extra any

		if err := decoder.Decode(&extra); err != io.EOF {
			if err == nil {
				err = errors.New(
					"multiple JSON values",
				)
			}

			writeAdminLoginJSONError(w, err)
			return
		}

		if input.Username == "" || input.Password == "" {
			writeAPIError(
				w,
				http.StatusBadRequest,
				"invalid_request",
				"username and password required",
			)
			return
		}

		result, err := auth.Login(
			r.Context(),
			input.Username,
			input.Password,
			now,
		)

		if errors.Is(
			err,
			ErrAdminInvalidCredentials,
		) {
			writeAPIError(
				w,
				http.StatusUnauthorized,
				"invalid_credentials",
				"invalid username or password",
			)
			return
		}

		if err != nil {
			// Never log the supplied password or tokens.
			logger.Print(
				"administrator login: internal authentication error",
			)

			writeAPIError(
				w,
				http.StatusInternalServerError,
				"internal_error",
				"internal server error",
			)
			return
		}

		cookie, err := newAdminSessionCookie(
			result.SessionToken,
			result.ExpiresAt,
		)

		if err != nil {
			logger.Print(
				"administrator login: invalid session result",
			)

			writeAPIError(
				w,
				http.StatusInternalServerError,
				"internal_error",
				"internal server error",
			)
			return
		}

		// Session token is sent only through the
		// Secure, HttpOnly cookie.
		http.SetCookie(w, cookie)

		w.Header().Set(
			"Content-Type",
			"application/json",
		)

		w.WriteHeader(http.StatusOK)

		if err := json.NewEncoder(w).Encode(result); err != nil {
			logger.Print(
				"administrator login: encode response failed",
			)
		}
	})
}

func validAdminJSONParameters(
	params map[string]string,
) bool {
	if len(params) == 0 {
		return true
	}

	if len(params) != 1 {
		return false
	}

	return strings.EqualFold(
		params["charset"],
		"utf-8",
	)
}

func writeAdminLoginJSONError(
	w http.ResponseWriter,
	err error,
) {
	var maxBytesErr *http.MaxBytesError

	if errors.As(err, &maxBytesErr) {
		writeAPIError(
			w,
			http.StatusRequestEntityTooLarge,
			"request_too_large",
			"login request too large",
		)
		return
	}

	writeAPIError(
		w,
		http.StatusBadRequest,
		"invalid_json",
		"invalid login request",
	)
}
