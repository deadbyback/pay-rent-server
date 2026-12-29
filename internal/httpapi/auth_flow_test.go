package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/deadbyback/pay-rent-server/internal/auth"
	"github.com/deadbyback/pay-rent-server/internal/httpapi"
	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
	"github.com/deadbyback/pay-rent-server/internal/testdb"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type outbox struct {
	mu   sync.Mutex
	sent []auth.Message
}

func (o *outbox) Send(_ context.Context, m auth.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, m)
	return nil
}

var codeRe = regexp.MustCompile(`\b\d{6}\b`)

func (o *outbox) lastCode(t *testing.T, to string) string {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := len(o.sent) - 1; i >= 0; i-- {
		if o.sent[i].To == to {
			return codeRe.FindString(o.sent[i].Text)
		}
	}
	t.Fatalf("no email to %s", to)
	return ""
}

// fakeGoogle accepts "google:<sub>:<email>" as an ID token.
type fakeGoogle struct{}

func (fakeGoogle) Verify(_ context.Context, token string) (auth.GoogleIdentity, error) {
	var sub, email string
	if m := regexp.MustCompile(`^google:([^:]+):(.+)$`).FindStringSubmatch(token); m != nil {
		sub, email = m[1], m[2]
		return auth.GoogleIdentity{Subject: sub, Email: email}, nil
	}
	return auth.GoogleIdentity{}, errors.New("bad token")
}

type env struct {
	t      *testing.T
	h      http.Handler
	clock  *clock
	outbox *outbox
	pool   *pgxpool.Pool
}

func newEnv(t *testing.T) *env {
	return newEnvWith(t, envOptions{})
}

// envOptions tunes the server under test.
type envOptions struct {
	trustProxyHeaders bool // take the client IP from X-Forwarded-For, as behind Caddy
	mailDailyLimit    int  // zero: the server's default
}

func newEnvWith(t *testing.T, o envOptions) *env {
	pool := testdb.Open(t, "test_httpapi_auth")
	clk := &clock{t: time.Now().UTC()}
	tokens, err := auth.NewTokenIssuer(make([]byte, 32), clk.now)
	if err != nil {
		t.Fatal(err)
	}
	box := &outbox{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := auth.NewService(auth.Config{
		Pool: pool, Tokens: tokens, Google: fakeGoogle{}, Mailer: box,
		CodeSecret: []byte("test-secret"), Log: log, Now: clk.now,
		MailDailyLimit: o.mailDailyLimit,
	})
	h := httpapi.NewRouter(httpapi.Deps{
		Log: log, DB: pool, Auth: svc, Sync: syncsvc.NewService(pool, log, clk.now), Release: "test",
		TrustProxyHeaders: o.trustProxyHeaders,
	})
	return &env{t: t, h: h, clock: clk, outbox: box, pool: pool}
}

type resp struct {
	status int
	body   []byte
}

func (r resp) problem(t *testing.T) string {
	t.Helper()
	var p gen.Problem
	if err := json.Unmarshal(r.body, &p); err != nil {
		t.Fatalf("not a problem body: %s", r.body)
	}
	return p.Code
}

func (e *env) call(method, path, token string, body any, headers ...string) resp {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			e.t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return resp{status: rec.Code, body: rec.Body.Bytes()}
}

func (e *env) expect(r resp, status int, code string) {
	e.t.Helper()
	if r.status != status {
		e.t.Fatalf("status = %d, want %d: %s", r.status, status, r.body)
	}
	if code != "" {
		if got := r.problem(e.t); got != code {
			e.t.Fatalf("problem code = %q, want %q", got, code)
		}
	}
}

func decode[T any](t *testing.T, r resp) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(r.body, &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, r.body)
	}
	return v
}

var android = map[string]any{"platform": "android", "name": "Pixel 8", "app_version": "0.3.0", "schema_version": 9}

func (e *env) signInByEmail(email string) gen.AuthResult {
	e.t.Helper()
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": email}), http.StatusNoContent, "")
	code := e.outbox.lastCode(e.t, email)
	r := e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": email, "code": code, "device": android})
	e.expect(r, http.StatusOK, "")
	return decode[gen.AuthResult](e.t, r)
}

func TestEmailSignIn(t *testing.T) {
	e := newEnv(t)

	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "not-an-email"}), http.StatusBadRequest, "invalid_email")
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "Alex@Example.com"}, "Accept-Language", "uk-UA"),
		http.StatusNoContent, "")
	code := e.outbox.lastCode(t, "alex@example.com")
	if subj := e.outbox.sent[0].Subject; !strings.HasPrefix(subj, "Код для входу") {
		t.Errorf("email not in Ukrainian: %q", subj)
	}

	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	e.expect(e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": "alex@example.com", "code": wrong, "device": android}),
		http.StatusUnauthorized, "invalid_code")
	e.expect(e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": "alex@example.com", "code": code, "device": map[string]any{"platform": "toaster"}}),
		http.StatusBadRequest, "invalid_request")

	r := e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": "alex@example.com", "code": code, "device": android}, "Accept-Language", "uk")
	e.expect(r, http.StatusOK, "")
	res := decode[gen.AuthResult](t, r)
	if !res.IsNewUser || res.User.Email != "alex@example.com" || res.User.Locale != "uk" || res.TokenType != "Bearer" {
		t.Errorf("unexpected result: %+v", res)
	}
	if len(res.User.SignInMethods) != 1 || res.User.SignInMethods[0] != "email" {
		t.Errorf("sign-in methods = %v", res.User.SignInMethods)
	}

	// The code is single-use.
	e.expect(e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": "alex@example.com", "code": code, "device": android}),
		http.StatusUnauthorized, "invalid_code")

	// Second sign-in: same account, not new.
	again := e.signInByEmail("alex@example.com")
	if again.IsNewUser || again.User.Id != res.User.Id {
		t.Errorf("second sign-in: %+v", again)
	}

	me := decode[gen.User](t, e.call("GET", "/v1/me", res.AccessToken, nil))
	if me.Id != res.User.Id {
		t.Errorf("me = %+v", me)
	}
	e.expect(e.call("GET", "/v1/me", "", nil), http.StatusUnauthorized, "unauthorized")
	e.expect(e.call("GET", "/v1/me", "garbage", nil), http.StatusUnauthorized, "unauthorized")

	upd := decode[gen.User](t, e.call("PATCH", "/v1/me", res.AccessToken, map[string]any{"locale": "ru"}))
	if upd.Locale != "ru" {
		t.Errorf("locale = %q", upd.Locale)
	}
	e.expect(e.call("PATCH", "/v1/me", res.AccessToken, map[string]any{"locale": "de"}), http.StatusBadRequest, "invalid_request")

	// Access tokens expire.
	e.clock.advance(auth.AccessTTL + time.Minute)
	e.expect(e.call("GET", "/v1/me", res.AccessToken, nil), http.StatusUnauthorized, "unauthorized")
}

func TestCodeAttemptsAndExpiry(t *testing.T) {
	e := newEnv(t)
	email := "attempts@example.com"
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": email}), http.StatusNoContent, "")
	code := e.outbox.lastCode(t, email)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for range 5 {
		e.expect(e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": email, "code": wrong, "device": android}),
			http.StatusUnauthorized, "invalid_code")
	}
	// Out of attempts: even the right code fails.
	e.expect(e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": email, "code": code, "device": android}),
		http.StatusUnauthorized, "invalid_code")

	// A new code works, but not after 10 minutes.
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": email}), http.StatusNoContent, "")
	code = e.outbox.lastCode(t, email)
	e.clock.advance(11 * time.Minute)
	e.expect(e.call("POST", "/v1/auth/email/verify", "", map[string]any{"email": email, "code": code, "device": android}),
		http.StatusUnauthorized, "invalid_code")
}

func TestCodeRateLimit(t *testing.T) {
	e := newEnv(t)
	for range 5 {
		e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "spam@example.com"}), http.StatusNoContent, "")
	}
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "spam@example.com"}), http.StatusTooManyRequests, "rate_limited")
}

func TestRefreshRotation(t *testing.T) {
	e := newEnv(t)
	first := e.signInByEmail("rotate@example.com")

	r := e.call("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": first.RefreshToken})
	e.expect(r, http.StatusOK, "")
	second := decode[gen.AuthResult](t, r)
	if second.RefreshToken == first.RefreshToken || second.SessionId != first.SessionId || second.IsNewUser {
		t.Fatalf("refresh did not rotate: %+v", second)
	}
	e.expect(e.call("GET", "/v1/me", second.AccessToken, nil), http.StatusOK, "")

	// A quick retry with the old token: rejected, session kept.
	e.expect(e.call("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": first.RefreshToken}),
		http.StatusUnauthorized, "refresh_superseded")
	e.expect(e.call("GET", "/v1/me", second.AccessToken, nil), http.StatusOK, "")

	// The old token later: leaked, the whole session is revoked.
	e.clock.advance(2 * time.Minute)
	e.expect(e.call("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": first.RefreshToken}),
		http.StatusUnauthorized, "refresh_reused")
	e.expect(e.call("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": second.RefreshToken}),
		http.StatusUnauthorized, "invalid_refresh_token")
	e.expect(e.call("GET", "/v1/me", second.AccessToken, nil), http.StatusUnauthorized, "unauthorized")

	e.expect(e.call("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": "nope"}),
		http.StatusUnauthorized, "invalid_refresh_token")
}

func TestGoogleSignInLinksByEmail(t *testing.T) {
	e := newEnv(t)
	byEmail := e.signInByEmail("linked@gmail.com")

	r := e.call("POST", "/v1/auth/google", "", map[string]any{"id_token": "google:sub-1:Linked@Gmail.com", "device": android})
	e.expect(r, http.StatusOK, "")
	byGoogle := decode[gen.AuthResult](t, r)
	if byGoogle.IsNewUser || byGoogle.User.Id != byEmail.User.Id {
		t.Errorf("google sign-in did not link to the email account: %+v", byGoogle)
	}
	if len(byGoogle.User.SignInMethods) != 2 {
		t.Errorf("sign-in methods = %v", byGoogle.User.SignInMethods)
	}

	r = e.call("POST", "/v1/auth/google", "", map[string]any{"id_token": "google:sub-2:fresh@gmail.com", "device": android})
	e.expect(r, http.StatusOK, "")
	if fresh := decode[gen.AuthResult](t, r); !fresh.IsNewUser || fresh.User.Email != "fresh@gmail.com" {
		t.Errorf("new google user: %+v", fresh)
	}

	e.expect(e.call("POST", "/v1/auth/google", "", map[string]any{"id_token": "forged", "device": android}),
		http.StatusUnauthorized, "invalid_token")
}

func TestSessionsAndLogout(t *testing.T) {
	e := newEnv(t)
	phone := e.signInByEmail("devices@example.com")
	tablet := e.signInByEmail("devices@example.com")

	list := decode[gen.ListSessions200JSONResponse](t, e.call("GET", "/v1/me/sessions", phone.AccessToken, nil))
	if len(list.Sessions) != 2 {
		t.Fatalf("sessions = %+v", list.Sessions)
	}
	current := 0
	for _, s := range list.Sessions {
		if s.Current {
			current++
			if s.Id != phone.SessionId || s.DeviceName == nil || *s.DeviceName != "Pixel 8" {
				t.Errorf("current session = %+v", s)
			}
		}
	}
	if current != 1 {
		t.Errorf("%d sessions marked current", current)
	}

	// Sign the tablet out from the phone.
	e.expect(e.call("DELETE", "/v1/me/sessions/"+tablet.SessionId.String(), phone.AccessToken, nil), http.StatusNoContent, "")
	e.expect(e.call("GET", "/v1/me", tablet.AccessToken, nil), http.StatusUnauthorized, "unauthorized")
	e.expect(e.call("DELETE", "/v1/me/sessions/"+tablet.SessionId.String(), phone.AccessToken, nil), http.StatusNotFound, "not_found")
	e.expect(e.call("DELETE", "/v1/me/sessions/not-a-uuid", phone.AccessToken, nil), http.StatusBadRequest, "invalid_request")

	// Another user cannot revoke this one's session.
	stranger := e.signInByEmail("stranger@example.com")
	e.expect(e.call("DELETE", "/v1/me/sessions/"+phone.SessionId.String(), stranger.AccessToken, nil), http.StatusNotFound, "not_found")

	e.expect(e.call("POST", "/v1/auth/logout", phone.AccessToken, nil), http.StatusNoContent, "")
	e.expect(e.call("GET", "/v1/me", phone.AccessToken, nil), http.StatusUnauthorized, "unauthorized")
	e.expect(e.call("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": phone.RefreshToken}),
		http.StatusUnauthorized, "invalid_refresh_token")
}
