package auth

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// GoogleJWKSURL lists Google's current ID-token signing keys.
const GoogleJWKSURL = "https://www.googleapis.com/oauth2/v3/certs"

var googleIssuers = []string{"accounts.google.com", "https://accounts.google.com"}

// GoogleIdentity is what a verified ID token tells about the person.
type GoogleIdentity struct {
	Subject string
	Email   string
}

// GoogleVerifier checks Google ID tokens against Google's published keys.
type GoogleVerifier struct {
	clientIDs []string
	jwksURL   string
	client    *http.Client
	now       func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	expires   time.Time
	lastFetch time.Time
}

// NewGoogleVerifier accepts tokens whose audience is one of clientIDs.
func NewGoogleVerifier(clientIDs []string, jwksURL string, client *http.Client, now func() time.Time) *GoogleVerifier {
	return &GoogleVerifier{clientIDs: clientIDs, jwksURL: jwksURL, client: client, now: now}
}

type googleClaims struct {
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"` // bool, sometimes the string "true"
	jwt.RegisteredClaims
}

// Verify validates signature, issuer, audience, expiry and that the email
// is verified.
func (g *GoogleVerifier) Verify(ctx context.Context, raw string) (GoogleIdentity, error) {
	if len(g.clientIDs) == 0 {
		return GoogleIdentity{}, errors.New("google sign-in is not configured")
	}
	var c googleClaims
	_, err := jwt.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return g.key(ctx, kid)
	},
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(time.Minute),
		jwt.WithTimeFunc(g.now),
	)
	if err != nil {
		return GoogleIdentity{}, err
	}
	if !slices.Contains(googleIssuers, c.Issuer) {
		return GoogleIdentity{}, fmt.Errorf("unexpected issuer %q", c.Issuer)
	}
	if !slices.ContainsFunc(c.Audience, func(a string) bool { return slices.Contains(g.clientIDs, a) }) {
		return GoogleIdentity{}, errors.New("token is for another client")
	}
	if c.Subject == "" || c.Email == "" {
		return GoogleIdentity{}, errors.New("token has no subject or email")
	}
	switch v := c.EmailVerified.(type) {
	case bool:
		if !v {
			return GoogleIdentity{}, errors.New("email is not verified")
		}
	case string:
		if v != "true" {
			return GoogleIdentity{}, errors.New("email is not verified")
		}
	default:
		return GoogleIdentity{}, errors.New("email is not verified")
	}
	return GoogleIdentity{Subject: c.Subject, Email: c.Email}, nil
}

// key returns the public key for kid, refreshing the cache when it expired
// or the kid is unknown (at most once a minute for unknown kids).
func (g *GoogleVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.now()
	if k, ok := g.keys[kid]; ok && now.Before(g.expires) {
		return k, nil
	}
	if now.Sub(g.lastFetch) < time.Minute && now.Before(g.expires) {
		return nil, fmt.Errorf("unknown key id %q", kid)
	}
	keys, ttl, err := g.fetch(ctx)
	g.lastFetch = now
	if err != nil {
		if k, ok := g.keys[kid]; ok {
			return k, nil // Google unreachable: keep using the last known keys
		}
		return nil, err
	}
	g.keys, g.expires = keys, now.Add(ttl)
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown key id %q", kid)
}

func (g *GoogleVerifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.jwksURL, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("fetch google keys: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("fetch google keys: status %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return nil, 0, fmt.Errorf("decode google keys: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, 0, errors.New("google returned no RSA keys")
	}
	return keys, maxAge(resp.Header.Get("Cache-Control")), nil
}

func maxAge(cacheControl string) time.Duration {
	for _, part := range strings.Split(cacheControl, ",") {
		part = strings.TrimSpace(part)
		if v, ok := strings.CutPrefix(part, "max-age="); ok {
			if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
				return time.Duration(secs) * time.Second
			}
		}
	}
	return time.Hour
}
