package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func fixedNow(t time.Time) func() time.Time { return func() time.Time { return t } }

func TestTokenIssuerRoundTrip(t *testing.T) {
	seed := make([]byte, 32)
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	issuer, err := NewTokenIssuer(seed, fixedNow(now))
	if err != nil {
		t.Fatal(err)
	}
	user, session := uuid.New(), uuid.New()
	token, exp, err := issuer.Issue(user, session)
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(now.Add(AccessTTL)) {
		t.Errorf("exp = %v", exp)
	}
	claims, err := issuer.Verify(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if claims.UserID != user || claims.SessionID != session {
		t.Errorf("claims = %+v", claims)
	}

	// Expired (beyond leeway).
	late, _ := NewTokenIssuer(seed, fixedNow(now.Add(AccessTTL+time.Minute)))
	if _, err := late.Verify(token); err == nil {
		t.Error("expired token accepted")
	}
	// Another key.
	other, _ := NewTokenIssuer(append(make([]byte, 31), 1), fixedNow(now))
	if _, err := other.Verify(token); err == nil {
		t.Error("token signed by another key accepted")
	}
	// Tampered payload.
	parts := strings.Split(token, ".")
	parts[1] = base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"x"}`))
	if _, err := issuer.Verify(strings.Join(parts, ".")); err == nil {
		t.Error("tampered token accepted")
	}
	if _, err := NewTokenIssuer([]byte("short"), time.Now); err == nil {
		t.Error("short key accepted")
	}
}

func TestNormalizeEmail(t *testing.T) {
	ok := map[string]string{
		" Alex@Example.COM ":     "alex@example.com",
		"first.last+tag@mail.ua": "first.last+tag@mail.ua",
	}
	for in, want := range ok {
		if got, valid := NormalizeEmail(in); !valid || got != want {
			t.Errorf("NormalizeEmail(%q) = %q, %v", in, got, valid)
		}
	}
	for _, in := range []string{"", "alex", "alex@localhost", "Alex <alex@example.com>", "a@b.", "@example.com", strings.Repeat("a", 250) + "@x.ua"} {
		if _, valid := NormalizeEmail(in); valid {
			t.Errorf("NormalizeEmail(%q) accepted", in)
		}
	}
}

func TestCodes(t *testing.T) {
	for range 100 {
		c, err := newCode()
		if err != nil || !validCodeFormat(c) {
			t.Fatalf("newCode() = %q, %v", c, err)
		}
	}
	secret := []byte("s")
	if string(hashCode(secret, "a@b.ua", "123456")) == string(hashCode(secret, "c@d.ua", "123456")) {
		t.Error("code hash does not depend on the address")
	}
	for _, c := range []string{"12345", "1234567", "12345a", "١٢٣٤٥٦"} {
		if validCodeFormat(c) {
			t.Errorf("validCodeFormat(%q) = true", c)
		}
	}
}

func TestLimiter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(2, time.Hour, func() time.Time { return now })
	for i, want := range []bool{true, true, false} {
		if got := l.allow("k"); got != want {
			t.Fatalf("call %d: allow = %v, want %v", i+1, got, want)
		}
	}
	if !l.allow("other") {
		t.Error("keys are not independent")
	}
	now = now.Add(time.Hour)
	if !l.allow("k") {
		t.Error("window did not reset")
	}
}

func TestNormalizeLocale(t *testing.T) {
	cases := map[string]string{"": "en", "uk-UA,uk;q=0.9": "uk", "de-DE, ru;q=0.8": "ru", "fr": "en"}
	for in, want := range cases {
		if got := NormalizeLocale(in); got != want {
			t.Errorf("NormalizeLocale(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCodeEmailLocales(t *testing.T) {
	for _, l := range append(Locales, "xx") {
		m := codeEmail("a@b.ua", l, "042137")
		if !strings.Contains(m.Subject, "042137") || !strings.Contains(m.Text, "042137") || !strings.Contains(m.HTML, "042137") {
			t.Errorf("%s: code missing in %+v", l, m)
		}
	}
}

// fakeGoogle serves a JWKS with one RSA key and signs ID tokens with it.
type fakeGoogle struct {
	key    *rsa.PrivateKey
	kid    string
	server *httptest.Server
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := &fakeGoogle{key: key, kid: "k1"}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=600")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": g.kid, "kty": "RSA", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(g.server.Close)
	return g
}

func (g *fakeGoogle) token(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = g.kid
	s, err := tok.SignedString(g.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestGoogleVerifier(t *testing.T) {
	g := newFakeGoogle(t)
	now := time.Now()
	v := NewGoogleVerifier([]string{"server-client"}, g.server.URL, g.server.Client(), fixedNow(now))
	base := func() jwt.MapClaims {
		return jwt.MapClaims{
			"iss": "https://accounts.google.com", "aud": "server-client", "sub": "1234",
			"email": "Alex@Gmail.com", "email_verified": true,
			"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		}
	}

	id, err := v.Verify(context.Background(), g.token(t, base()))
	if err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	if id.Subject != "1234" || id.Email != "Alex@Gmail.com" {
		t.Errorf("identity = %+v", id)
	}

	bad := map[string]func(jwt.MapClaims){
		"other audience": func(c jwt.MapClaims) { c["aud"] = "someone-else" },
		"other issuer":   func(c jwt.MapClaims) { c["iss"] = "https://evil.example" },
		"expired":        func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Hour).Unix() },
		"unverified":     func(c jwt.MapClaims) { c["email_verified"] = false },
		"no email":       func(c jwt.MapClaims) { delete(c, "email") },
	}
	for name, mutate := range bad {
		t.Run(name, func(t *testing.T) {
			c := base()
			mutate(c)
			if _, err := v.Verify(context.Background(), g.token(t, c)); err == nil {
				t.Error("accepted")
			}
		})
	}

	// Signed by a key Google does not publish.
	other := newFakeGoogle(t)
	if _, err := v.Verify(context.Background(), other.token(t, base())); err == nil {
		t.Error("token from an unknown key accepted")
	}
	// Not configured.
	if _, err := NewGoogleVerifier(nil, g.server.URL, g.server.Client(), time.Now).Verify(context.Background(), "x"); err == nil {
		t.Error("verifier without client IDs accepted a token")
	}
}

func TestMaxAge(t *testing.T) {
	if maxAge("public, max-age=19800, must-revalidate") != 19800*time.Second || maxAge("") != time.Hour {
		t.Error("max-age not parsed")
	}
}

func TestClientKeys(t *testing.T) {
	cases := []struct{ ip, addr, network string }{
		{"203.0.113.7", "203.0.113.7", "203.0.113.0/24"},
		{"::ffff:203.0.113.7", "203.0.113.7", "203.0.113.0/24"},
		{"2001:db8:1:2:3:4:5:6", "2001:db8:1:2::/64", "2001:db8:1::/48"},
		{"2001:db8:1:2:ffff::1", "2001:db8:1:2::/64", "2001:db8:1::/48"},
		{"fe80::1%eth0", "fe80::/64", "fe80::/48"},
		{"", "unknown", "unknown"},
		{"garbage", "unknown", "unknown"},
	}
	for _, c := range cases {
		addr, network := clientKeys(c.ip)
		if addr != c.addr || network != c.network {
			t.Errorf("clientKeys(%q) = %q, %q; want %q, %q", c.ip, addr, network, c.addr, c.network)
		}
	}
}

func TestEmailLimitKey(t *testing.T) {
	cases := map[string]string{
		"user@example.com":        "user@example.com",
		"user+tag@example.com":    "user@example.com",
		"user+a+b@example.com":    "user@example.com",
		"us.er@example.com":       "us.er@example.com", // dots count outside Gmail
		"u.s.e.r+x@gmail.com":     "user@gmail.com",
		"user@googlemail.com":     "user@gmail.com",
		"+odd@example.com":        "+odd@example.com", // no name before the tag: leave as is
		"user@sub.gmail.com":      "user@sub.gmail.com",
		"first.last@gmail.com":    "firstlast@gmail.com",
		"first.last@notgmail.com": "first.last@notgmail.com",
		"not-an-address":          "not-an-address",
	}
	for in, want := range cases {
		if got := emailLimitKey(in); got != want {
			t.Errorf("emailLimitKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLimiterDoesNotWaveThroughAnEmptyKey(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(1, time.Hour, func() time.Time { return now })
	if !l.allow("") || l.allow("") {
		t.Error("an empty key must be limited like any other")
	}
}
