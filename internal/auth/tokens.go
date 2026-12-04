package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	tokenIssuer   = "pay-rent"
	tokenAudience = "pay-rent-api" //nolint:gosec // an audience name, not a credential
	// AccessTTL is how long an access token lives.
	AccessTTL = 15 * time.Minute
	// RefreshTTL is the sliding lifetime of a session's refresh token.
	RefreshTTL = 90 * 24 * time.Hour
	// refreshRetryWindow: a retired refresh token presented this soon after
	// rotation is a retry after a lost response, not a leak.
	refreshRetryWindow = 60 * time.Second
)

// TokenIssuer signs and verifies access tokens (JWT, EdDSA).
type TokenIssuer struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	kid  string
	now  func() time.Time
}

// NewTokenIssuer builds an issuer from a 32-byte Ed25519 seed.
func NewTokenIssuer(seed []byte, now func() time.Time) (*TokenIssuer, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("signing key must be %d bytes, got %d", ed25519.SeedSize, len(seed))
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("unexpected ed25519 public key type")
	}
	sum := sha256.Sum256(pub)
	return &TokenIssuer{priv: priv, pub: pub, kid: hex.EncodeToString(sum[:4]), now: now}, nil
}

// GenerateSigningKey returns a new random seed, base64-encoded, for
// PAYRENT_JWT_SIGNING_KEY.
func GenerateSigningKey() (string, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(seed), nil
}

type accessClaims struct {
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

// Claims are what a verified access token says.
type Claims struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
}

// Issue returns a signed access token and its expiry.
func (t *TokenIssuer) Issue(userID, sessionID uuid.UUID) (string, time.Time, error) {
	now := t.now()
	exp := now.Add(AccessTTL)
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, accessClaims{
		SessionID: sessionID.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    tokenIssuer,
			Subject:   userID.String(),
			Audience:  jwt.ClaimStrings{tokenAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	})
	token.Header["kid"] = t.kid
	signed, err := token.SignedString(t.priv)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, exp, nil
}

// Verify checks the signature, issuer, audience and expiry.
func (t *TokenIssuer) Verify(raw string) (Claims, error) {
	var c accessClaims
	_, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return t.pub, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithAudience(tokenAudience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
		jwt.WithTimeFunc(t.now),
	)
	if err != nil {
		return Claims{}, err
	}
	userID, err := uuid.Parse(c.Subject)
	if err != nil {
		return Claims{}, fmt.Errorf("bad subject: %w", err)
	}
	sessionID, err := uuid.Parse(c.SessionID)
	if err != nil {
		return Claims{}, fmt.Errorf("bad session id: %w", err)
	}
	return Claims{UserID: userID, SessionID: sessionID}, nil
}

// newRefreshToken returns an opaque refresh token and the hash stored in
// the database.
func newRefreshToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	return token, hashRefresh(token), nil
}

func hashRefresh(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
