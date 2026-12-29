// Package auth implements sign-in (email code, Google), device sessions and
// access/refresh tokens. Design: pay-rent docs/BACKEND.md §5, ADR-0009.
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/deadbyback/pay-rent-server/internal/store"
)

// Errors the HTTP layer maps to problem codes.
var (
	ErrInvalidEmail       = errors.New("invalid email")
	ErrInvalidRequest     = errors.New("invalid request")
	ErrRateLimited        = errors.New("rate limited")
	ErrInvalidCode        = errors.New("invalid or expired code")
	ErrInvalidToken       = errors.New("invalid token")
	ErrInvalidRefresh     = errors.New("invalid refresh token")
	ErrRefreshReused      = errors.New("refresh token reused")
	ErrRefreshSuperseded  = errors.New("refresh token already rotated")
	ErrUnauthorized       = errors.New("unauthorized")
	ErrNotFound           = errors.New("not found")
	ErrGoogleNotAvailable = errors.New("google sign-in is not configured")
)

// Locales the server writes emails in.
var Locales = []string{"en", "uk", "ru"}

// GoogleTokenVerifier is satisfied by *GoogleVerifier; tests swap it.
type GoogleTokenVerifier interface {
	Verify(ctx context.Context, idToken string) (GoogleIdentity, error)
}

// Device describes the device a session belongs to.
type Device struct {
	Name          *string
	Platform      string
	AppVersion    *string
	SchemaVersion *int32
}

// User is the account as the API shows it.
type User struct {
	ID            uuid.UUID
	Email         string
	Locale        string
	CreatedAt     time.Time
	SignInMethods []string
}

// Result is a successful sign-in or refresh.
type Result struct {
	User             User
	IsNewUser        bool
	SessionID        uuid.UUID
	AccessToken      string
	AccessExpiresAt  time.Time
	RefreshToken     string
	RefreshExpiresAt time.Time
}

// Principal is the authenticated caller of a request.
type Principal struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
}

// Config wires a Service.
type Config struct {
	Pool       *pgxpool.Pool
	Tokens     *TokenIssuer
	Google     GoogleTokenVerifier // nil disables Google sign-in
	Mailer     Mailer
	CodeSecret []byte
	Log        *slog.Logger
	Now        func() time.Time
	// MailDailyLimit caps the code e-mails the whole server sends per 24 hours,
	// to stay under the mail provider's quota. Zero means DefaultMailDailyLimit.
	MailDailyLimit int
}

// Limits on sign-in requests (documented in api/openapi.yaml).
const (
	codesPerEmailHour     = 5   // per mailbox, "+tag" and Gmail dots folded
	codesPerIPHour        = 20  // per client address (IPv6: /64)
	codesPerIPPerDay      = 40  // per client address
	codesPerNetworkPerDay = 120 // per network: IPv4 /24, IPv6 /48
	signInsPerIPHour      = 60  // code checks and Google sign-ins per client address
	day                   = 24 * time.Hour

	// DefaultMailDailyLimit is the daily cap on code e-mails for the whole
	// server: the free Brevo plan sends 300 a day and a little is left over.
	DefaultMailDailyLimit = 250
)

// Service is the sign-in and session logic.
type Service struct {
	pool       *pgxpool.Pool
	q          *store.Queries
	tokens     *TokenIssuer
	google     GoogleTokenVerifier
	mailer     Mailer
	codeSecret []byte
	log        *slog.Logger
	now        func() time.Time

	// Limits on code e-mails. The mail provider has a daily quota that is
	// shared by everybody, so the limits nest: one mailbox, one client, one
	// network, and the whole server per day.
	codesPerEmail      *limiter // codes sent to one mailbox, per hour
	codesPerIP         *limiter // code requests from one client address, per hour
	codesPerIPDay      *limiter // ... and per day
	codesPerNetworkDay *limiter // code requests from one network (/24, IPv6 /48), per day
	codesPerDay        *limiter // all codes sent by the server, per day
	signInsPerIP       *limiter // code checks and Google sign-ins from one IP
}

// NewService builds the service.
func NewService(c Config) *Service {
	now := c.Now
	if now == nil {
		now = time.Now
	}
	dailyCodes := c.MailDailyLimit
	if dailyCodes <= 0 {
		dailyCodes = DefaultMailDailyLimit
	}
	return &Service{
		pool:               c.Pool,
		q:                  store.New(c.Pool),
		tokens:             c.Tokens,
		google:             c.Google,
		mailer:             c.Mailer,
		codeSecret:         c.CodeSecret,
		log:                c.Log,
		now:                now,
		codesPerEmail:      newLimiter(codesPerEmailHour, time.Hour, now),
		codesPerIP:         newLimiter(codesPerIPHour, time.Hour, now),
		codesPerIPDay:      newLimiter(codesPerIPPerDay, day, now),
		codesPerNetworkDay: newLimiter(codesPerNetworkPerDay, day, now),
		codesPerDay:        newLimiter(dailyCodes, day, now),
		signInsPerIP:       newLimiter(signInsPerIPHour, time.Hour, now),
	}
}

// NormalizeLocale picks a supported locale from an Accept-Language value.
func NormalizeLocale(acceptLanguage string) string {
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		lang := strings.SplitN(tag, "-", 2)[0]
		for _, l := range Locales {
			if lang == l {
				return l
			}
		}
	}
	return "en"
}

// StartEmail sends a sign-in code. It answers nil for any well-formed
// address, so callers cannot tell whether an account exists.
func (s *Service) StartEmail(ctx context.Context, rawEmail, locale, ip string) error {
	email, ok := NormalizeEmail(rawEmail)
	if !ok {
		return ErrInvalidEmail
	}
	if !s.allowCode(ip, email) {
		return ErrRateLimited
	}
	code, err := newCode()
	if err != nil {
		return err
	}
	err = s.q.UpsertEmailCode(ctx, store.UpsertEmailCodeParams{
		Email:     email,
		CodeHash:  hashCode(s.codeSecret, email, code),
		ExpiresAt: s.now().Add(codeTTLMinutes * time.Minute),
	})
	if err != nil {
		return fmt.Errorf("store code: %w", err)
	}
	if err := s.mailer.Send(ctx, codeEmail(email, locale, code)); err != nil {
		return fmt.Errorf("send code: %w", err)
	}
	return nil
}

// allowCode counts one code request against every limit, cheapest scope
// first. A request that is turned away by a narrow limit does not use up the
// server-wide daily allowance of e-mails, and one that reaches the daily
// limit has already been counted against its own client and mailbox.
func (s *Service) allowCode(ip, email string) bool {
	addr, network := clientKeys(ip)
	return s.codesPerIP.allow(addr) &&
		s.codesPerIPDay.allow(addr) &&
		s.codesPerNetworkDay.allow(network) &&
		s.codesPerEmail.allow(emailLimitKey(email)) &&
		s.codesPerDay.allow("all")
}

// VerifyEmail signs in with an emailed code, creating the account on first
// use.
func (s *Service) VerifyEmail(ctx context.Context, rawEmail, code string, dev Device, locale, ip string) (Result, error) {
	email, ok := NormalizeEmail(rawEmail)
	if !ok {
		return Result{}, ErrInvalidEmail
	}
	if !validCodeFormat(code) || !validDevice(dev) {
		return Result{}, ErrInvalidRequest
	}
	if !s.allowSignIn(ip) {
		return Result{}, ErrRateLimited
	}

	var res Result
	codeErr := ErrInvalidCode
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		ok, err := s.consumeCode(ctx, q, email, code)
		if err != nil || !ok {
			return err
		}
		user, isNew, err := findOrCreateUser(ctx, q, "email", email, email, locale)
		if err != nil {
			return err
		}
		res, err = s.openSession(ctx, q, user, isNew, dev)
		codeErr = nil
		return err
	})
	if err != nil {
		return Result{}, err
	}
	if codeErr != nil {
		return Result{}, codeErr
	}
	return res, nil
}

// SignInGoogle signs in with a Google ID token.
func (s *Service) SignInGoogle(ctx context.Context, idToken string, dev Device, locale, ip string) (Result, error) {
	if s.google == nil {
		return Result{}, ErrGoogleNotAvailable
	}
	if idToken == "" || !validDevice(dev) {
		return Result{}, ErrInvalidRequest
	}
	if !s.allowSignIn(ip) {
		return Result{}, ErrRateLimited
	}
	id, err := s.google.Verify(ctx, idToken)
	if err != nil {
		s.log.InfoContext(ctx, "google token rejected", "error", err)
		return Result{}, ErrInvalidToken
	}
	email, ok := NormalizeEmail(id.Email)
	if !ok {
		return Result{}, ErrInvalidToken
	}

	var res Result
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		user, isNew, err := findOrCreateUser(ctx, q, "google", id.Subject, email, locale)
		if err != nil {
			return err
		}
		res, err = s.openSession(ctx, q, user, isNew, dev)
		return err
	})
	return res, err
}

// Refresh rotates a session's refresh token and issues a new access token.
func (s *Service) Refresh(ctx context.Context, token string) (Result, error) {
	if token == "" {
		return Result{}, ErrInvalidRefresh
	}
	hash := hashRefresh(token)
	var res Result
	outcome := ErrInvalidRefresh
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		sess, err := q.GetSessionByRefreshHashForUpdate(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return s.checkRetiredRefresh(ctx, q, hash, &outcome)
		}
		if err != nil {
			return err
		}
		if sess.RevokedAt != nil || !s.now().Before(sess.ExpiresAt) {
			return nil
		}
		user, err := q.GetUser(ctx, sess.UserID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		refresh, refreshHash, err := newRefreshToken()
		if err != nil {
			return err
		}
		refreshExp := s.now().Add(RefreshTTL)
		if err := q.RotateSessionRefresh(ctx, store.RotateSessionRefreshParams{
			ID: sess.ID, NewRefreshHash: refreshHash, ExpiresAt: refreshExp,
		}); err != nil {
			return err
		}
		access, accessExp, err := s.tokens.Issue(user.ID, sess.ID)
		if err != nil {
			return err
		}
		view, err := userView(ctx, q, user)
		if err != nil {
			return err
		}
		res = Result{
			User: view, SessionID: sess.ID,
			AccessToken: access, AccessExpiresAt: accessExp,
			RefreshToken: refresh, RefreshExpiresAt: refreshExp,
		}
		outcome = nil
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	if outcome != nil {
		return Result{}, outcome
	}
	return res, nil
}

// checkRetiredRefresh handles a token that is no longer current: a quick
// retry keeps the session, a late reuse revokes it.
func (s *Service) checkRetiredRefresh(ctx context.Context, q *store.Queries, hash []byte, outcome *error) error {
	sess, err := q.GetSessionByPrevRefreshHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if sess.RevokedAt != nil {
		return nil
	}
	if sess.RotatedAt != nil && s.now().Sub(*sess.RotatedAt) < refreshRetryWindow {
		*outcome = ErrRefreshSuperseded
		return nil
	}
	if _, err := q.RevokeSession(ctx, store.RevokeSessionParams{ID: sess.ID, UserID: sess.UserID}); err != nil {
		return err
	}
	s.log.WarnContext(ctx, "refresh token reused, session revoked", "user_id", sess.UserID, "session_id", sess.ID)
	*outcome = ErrRefreshReused
	return nil
}

// Authenticate verifies an access token and that its session is still open.
func (s *Service) Authenticate(ctx context.Context, accessToken string) (Principal, error) {
	claims, err := s.tokens.Verify(accessToken)
	if err != nil {
		return Principal{}, ErrUnauthorized
	}
	_, err = s.q.GetActiveSession(ctx, store.GetActiveSessionParams{ID: claims.SessionID, UserID: claims.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrUnauthorized
	}
	if err != nil {
		return Principal{}, err
	}
	return Principal(claims), nil
}

// Logout revokes the caller's session.
func (s *Service) Logout(ctx context.Context, p Principal) error {
	_, err := s.q.RevokeSession(ctx, store.RevokeSessionParams{ID: p.SessionID, UserID: p.UserID})
	return err
}

// GetUser returns the caller's account.
func (s *Service) GetUser(ctx context.Context, p Principal) (User, error) {
	user, err := s.q.GetUser(ctx, p.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthorized
	}
	if err != nil {
		return User{}, err
	}
	return userView(ctx, s.q, user)
}

// UpdateLocale changes the language of emails.
func (s *Service) UpdateLocale(ctx context.Context, p Principal, locale string) (User, error) {
	if !validLocale(locale) {
		return User{}, ErrInvalidRequest
	}
	user, err := s.q.UpdateUserLocale(ctx, store.UpdateUserLocaleParams{ID: p.UserID, Locale: locale})
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthorized
	}
	if err != nil {
		return User{}, err
	}
	return userView(ctx, s.q, user)
}

// ListSessions returns the caller's open sessions.
func (s *Service) ListSessions(ctx context.Context, p Principal) ([]store.Session, error) {
	return s.q.ListActiveSessions(ctx, p.UserID)
}

// RevokeSession signs one of the caller's devices out.
func (s *Service) RevokeSession(ctx context.Context, p Principal, sessionID uuid.UUID) error {
	n, err := s.q.RevokeSession(ctx, store.RevokeSessionParams{ID: sessionID, UserID: p.UserID})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) openSession(ctx context.Context, q *store.Queries, user store.User, isNew bool, dev Device) (Result, error) {
	refresh, refreshHash, err := newRefreshToken()
	if err != nil {
		return Result{}, err
	}
	refreshExp := s.now().Add(RefreshTTL)
	sess, err := q.CreateSession(ctx, store.CreateSessionParams{
		UserID:        user.ID,
		RefreshHash:   refreshHash,
		DeviceName:    dev.Name,
		Platform:      dev.Platform,
		AppVersion:    dev.AppVersion,
		SchemaVersion: dev.SchemaVersion,
		ExpiresAt:     refreshExp,
	})
	if err != nil {
		return Result{}, fmt.Errorf("create session: %w", err)
	}
	access, accessExp, err := s.tokens.Issue(user.ID, sess.ID)
	if err != nil {
		return Result{}, err
	}
	view, err := userView(ctx, q, user)
	if err != nil {
		return Result{}, err
	}
	return Result{
		User: view, IsNewUser: isNew, SessionID: sess.ID,
		AccessToken: access, AccessExpiresAt: accessExp,
		RefreshToken: refresh, RefreshExpiresAt: refreshExp,
	}, nil
}

// findOrCreateUser resolves a sign-in identity to an account: the identity
// itself, else an account with the same (verified) email, else a new one.
func findOrCreateUser(ctx context.Context, q *store.Queries, provider, subject, email, locale string) (store.User, bool, error) {
	user, err := q.GetUserByIdentity(ctx, store.GetUserByIdentityParams{Provider: provider, Subject: subject})
	if err == nil {
		return user, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.User{}, false, err
	}
	isNew := false
	user, err = q.GetUserByEmail(ctx, email)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if !validLocale(locale) {
			locale = "en"
		}
		user, err = q.CreateUser(ctx, store.CreateUserParams{Email: email, Locale: locale})
		if err != nil {
			return store.User{}, false, fmt.Errorf("create user: %w", err)
		}
		isNew = true
	case err != nil:
		return store.User{}, false, err
	}
	err = q.CreateIdentity(ctx, store.CreateIdentityParams{UserID: user.ID, Provider: provider, Subject: subject})
	if err != nil {
		return store.User{}, false, fmt.Errorf("link identity: %w", err)
	}
	return user, isNew, nil
}

func userView(ctx context.Context, q *store.Queries, u store.User) (User, error) {
	providers, err := q.ListUserProviders(ctx, u.ID)
	if err != nil {
		return User{}, err
	}
	return User{ID: u.ID, Email: u.Email, Locale: u.Locale, CreatedAt: u.CreatedAt, SignInMethods: providers}, nil
}

func validLocale(l string) bool {
	for _, v := range Locales {
		if l == v {
			return true
		}
	}
	return false
}

func validDevice(d Device) bool {
	switch d.Platform {
	case "android", "ios", "web":
	default:
		return false
	}
	if d.Name != nil && len(*d.Name) > 100 {
		return false
	}
	if d.AppVersion != nil && len(*d.AppVersion) > 50 {
		return false
	}
	return d.SchemaVersion == nil || *d.SchemaVersion >= 1
}

// allowSignIn counts one code check or Google sign-in against the client's
// hourly allowance.
func (s *Service) allowSignIn(ip string) bool {
	addr, _ := clientKeys(ip)
	return s.signInsPerIP.allow(addr)
}
