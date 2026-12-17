package manager

import (
	"context"
	"errors"
	"fmt"
	"time"

	"hma-next/internal/storage"
)

// RenewCSRF generates a new random CSRF token for an
// existing, valid administrator session.
//
// Only the SHA-256 hash is stored in SQLite.
// The plaintext token is returned once to the caller.
//
// The HTTP endpoint MUST verify direct HTTPS,
// the request Origin and the session cookie before
// returning the token.
//
// Rotating CSRF invalidates the previous token for
// every browser tab using the same session.
func (s *AdminAuthService) RenewCSRF(
	ctx context.Context,
	sessionToken string,
	now time.Time,
) (string, error) {
	if s == nil || s.sessions == nil {
		return "", errors.New(
			"administrator authentication service is required",
		)
	}

	if now.IsZero() {
		return "", errors.New(
			"CSRF renewal time is required",
		)
	}

	// Validate the existing session before generating
	// a replacement token.
	session, err := s.Authenticate(
		ctx,
		sessionToken,
		now,
	)

	if err != nil {
		return "", err
	}

	newToken, newHash, err := newAdminToken()

	if err != nil {
		return "", fmt.Errorf(
			"generate administrator CSRF token: %w",
			err,
		)
	}

	// Rotation is atomic. The storage layer checks
	// expiration and revocation again to close the
	// window between authentication and this UPDATE.
	err = s.sessions.RotateCSRF(
		ctx,
		session.TokenHash,
		newHash,
		now.UTC(),
	)

	if errors.Is(err, storage.ErrNotFound) {
		return "", ErrAdminInvalidSession
	}

	if err != nil {
		return "", fmt.Errorf(
			"renew administrator CSRF token: %w",
			err,
		)
	}

	return newToken, nil
}
