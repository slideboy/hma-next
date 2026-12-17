package manager

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"hma-next/internal/storage"
)

const (
	adminSessionTTL = 12 * time.Hour
	adminTokenBytes = 32
)

var (
	ErrAdminInvalidCredentials = errors.New(
		"invalid administrator credentials",
	)

	ErrAdminInvalidSession = errors.New(
		"invalid or expired administrator session",
	)

	ErrAdminInvalidCSRF = errors.New(
		"invalid administrator CSRF token",
	)
)

type AdminAuthService struct {
	users    *storage.AdminUserStore
	sessions *storage.AdminSessionStore
}

// AdminLoginResult contains short-lived plaintext tokens.
// SessionToken must only be delivered via a Secure,
// HttpOnly cookie by the HTTP login handler.
type AdminLoginResult struct {
	SessionToken string    `json:"-"`
	CSRFToken    string    `json:"csrf_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func NewAdminAuthService(
	users *storage.AdminUserStore,
	sessions *storage.AdminSessionStore,
) (*AdminAuthService, error) {
	if users == nil || sessions == nil {
		return nil, errors.New(
			"administrator authentication stores are required",
		)
	}

	return &AdminAuthService{
		users:    users,
		sessions: sessions,
	}, nil
}

// Perform equivalent Argon2 work when a username is
// unknown, reducing username-enumeration timing differences.
func dummyAdminPasswordCheck(password string) {
	const dummySalt = "hma-auth-dummy!!"

	derived := argon2.IDKey(
		[]byte(password),
		[]byte(dummySalt),
		adminArgon2Iterations,
		adminArgon2MemoryKiB,
		adminArgon2Threads,
		adminArgon2HashBytes,
	)

	for i := range derived {
		derived[i] = 0
	}
}

func newAdminToken() (string, []byte, error) {
	random := make([]byte, adminTokenBytes)

	if _, err := rand.Read(random); err != nil {
		return "", nil, fmt.Errorf(
			"generate administrator token: %w",
			err,
		)
	}

	token := base64.RawURLEncoding.EncodeToString(random)
	digest := sha256.Sum256(random)

	for i := range random {
		random[i] = 0
	}

	return token, digest[:], nil
}

func decodeAdminToken(token string) ([]byte, error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(
		adminTokenBytes,
	) {
		return nil, ErrAdminInvalidSession
	}

	raw, err := base64.RawURLEncoding.Strict().
		DecodeString(token)

	if err != nil || len(raw) != adminTokenBytes {
		return nil, ErrAdminInvalidSession
	}

	return raw, nil
}

// Login verifies an administrator password and creates
// a session. The caller must supply trusted server time.
func (s *AdminAuthService) Login(
	ctx context.Context,
	username string,
	password string,
	now time.Time,
) (AdminLoginResult, error) {
	if now.IsZero() {
		return AdminLoginResult{}, errors.New(
			"authentication time is required",
		)
	}

	if len(password) > adminPasswordMaxBytes ||
		!utf8.ValidString(password) {
		return AdminLoginResult{}, ErrAdminInvalidCredentials
	}

	user, err := s.users.FindByUsername(ctx, username)

	if errors.Is(err, storage.ErrNotFound) {
		dummyAdminPasswordCheck(password)
		return AdminLoginResult{}, ErrAdminInvalidCredentials
	}

	if err != nil {
		return AdminLoginResult{}, fmt.Errorf(
			"lookup administrator: %w",
			err,
		)
	}

	valid, verifyErr := VerifyAdminPassword(
		password,
		user.PasswordHash,
	)

	if verifyErr != nil {
		dummyAdminPasswordCheck(password)
		return AdminLoginResult{}, ErrAdminInvalidCredentials
	}

	if !valid {
		return AdminLoginResult{}, ErrAdminInvalidCredentials
	}

	sessionToken, sessionHash, err := newAdminToken()
	if err != nil {
		return AdminLoginResult{}, err
	}

	csrfToken, csrfHash, err := newAdminToken()
	if err != nil {
		return AdminLoginResult{}, err
	}

	createdAt := now.UTC()
	expiresAt := createdAt.Add(adminSessionTTL)

	err = s.sessions.Create(ctx, storage.AdminSession{
		TokenHash:     sessionHash,
		AdminUserID:   user.ID,
		CSRFTokenHash: csrfHash,
		CreatedAt:     createdAt,
		ExpiresAt:     expiresAt,
	})

	if err != nil {
		return AdminLoginResult{}, fmt.Errorf(
			"create administrator login session: %w",
			err,
		)
	}

	return AdminLoginResult{
		SessionToken: sessionToken,
		CSRFToken:    csrfToken,
		ExpiresAt:    expiresAt,
	}, nil
}

// Authenticate verifies an existing session token.
func (s *AdminAuthService) Authenticate(
	ctx context.Context,
	sessionToken string,
	now time.Time,
) (storage.AdminSession, error) {
	if now.IsZero() {
		return storage.AdminSession{}, errors.New(
			"session validation time is required",
		)
	}

	raw, err := decodeAdminToken(sessionToken)
	if err != nil {
		return storage.AdminSession{}, ErrAdminInvalidSession
	}

	digest := sha256.Sum256(raw)

	session, err := s.sessions.FindValid(
		ctx,
		digest[:],
		now.UTC(),
	)

	if errors.Is(err, storage.ErrNotFound) {
		return storage.AdminSession{}, ErrAdminInvalidSession
	}

	if err != nil {
		return storage.AdminSession{}, fmt.Errorf(
			"validate administrator session: %w",
			err,
		)
	}

	return session, nil
}

// AuthenticateWithCSRF must be used for
// state-changing administrator HTTP requests.
func (s *AdminAuthService) AuthenticateWithCSRF(
	ctx context.Context,
	sessionToken string,
	csrfToken string,
	now time.Time,
) (storage.AdminSession, error) {
	session, err := s.Authenticate(
		ctx,
		sessionToken,
		now,
	)

	if err != nil {
		return storage.AdminSession{}, err
	}

	raw, err := decodeAdminToken(csrfToken)
	if err != nil {
		return storage.AdminSession{}, ErrAdminInvalidCSRF
	}

	digest := sha256.Sum256(raw)

	if subtle.ConstantTimeCompare(
		digest[:],
		session.CSRFTokenHash,
	) != 1 {
		return storage.AdminSession{}, ErrAdminInvalidCSRF
	}

	return session, nil
}

// Logout revokes the session identified by its token.
// Repeated logout requests are harmless.
func (s *AdminAuthService) Logout(
	ctx context.Context,
	sessionToken string,
	now time.Time,
) error {
	if now.IsZero() {
		return errors.New(
			"session revocation time is required",
		)
	}

	raw, err := decodeAdminToken(sessionToken)
	if err != nil {
		return ErrAdminInvalidSession
	}

	digest := sha256.Sum256(raw)

	if err := s.sessions.Revoke(
		ctx,
		digest[:],
		now.UTC(),
	); err != nil {
		return fmt.Errorf(
			"logout administrator session: %w",
			err,
		)
	}

	return nil
}
