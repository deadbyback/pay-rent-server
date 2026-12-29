package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Rate limits of POST /v1/auth/email/start and /v1/auth/email/verify. Every
// "turned away" case also checks that no e-mail went out: the mail provider's
// daily quota is what the limits protect. Addresses use the reserved
// example.com / example.net domains.

func (e *env) mails() int {
	e.outbox.mu.Lock()
	defer e.outbox.mu.Unlock()
	return len(e.outbox.sent)
}

// start asks for a code; xff is the X-Forwarded-For value ("" for none).
func (e *env) start(email, xff string) resp {
	e.t.Helper()
	if xff == "" {
		return e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": email})
	}
	return e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": email}, "X-Forwarded-For", xff)
}

func (e *env) verify(email, code, xff string) resp {
	e.t.Helper()
	body := map[string]any{"email": email, "code": code, "device": android}
	if xff == "" {
		return e.call("POST", "/v1/auth/email/verify", "", body)
	}
	return e.call("POST", "/v1/auth/email/verify", "", body, "X-Forwarded-For", xff)
}

func (e *env) startOK(email, xff string) {
	e.t.Helper()
	e.expect(e.start(email, xff), http.StatusNoContent, "")
}

func (e *env) startLimited(email, xff string) {
	e.t.Helper()
	before := e.mails()
	e.expect(e.start(email, xff), http.StatusTooManyRequests, "rate_limited")
	if got := e.mails(); got != before {
		e.t.Fatalf("a rate-limited request sent %d e-mail(s)", got-before)
	}
}

func TestCodeLimitPerAddressSendsNothingOverTheLimit(t *testing.T) {
	e := newEnv(t)
	for range 5 {
		e.startOK("spam@example.com", "")
	}
	e.startLimited("spam@example.com", "")
	if e.mails() != 5 {
		t.Fatalf("mails = %d, want 5", e.mails())
	}
	// The allowance comes back after an hour.
	e.clock.advance(time.Hour)
	e.startOK("spam@example.com", "")
}

func TestCodeLimitCountsSpellingsOfOneMailbox(t *testing.T) {
	e := newEnv(t)
	// Upper case, "+tag" suffixes and the Gmail dot/googlemail spellings all
	// reach one inbox, so they share one allowance of 5 per hour.
	for _, addr := range []string{
		"Victim@Example.com", "victim+1@example.com", "victim+2@example.com", "VICTIM+news@example.com", " victim@example.com ",
	} {
		e.startOK(addr, "")
	}
	e.startLimited("victim+99@example.com", "")
	e.startLimited("victim@example.com", "")

	for _, addr := range []string{"jane.doe@gmail.com", "janedoe@gmail.com", "j.a.n.e.d.o.e+x@gmail.com", "janedoe@googlemail.com", "Jane.Doe+y@gmail.com"} {
		e.startOK(addr, "")
	}
	e.startLimited("jane.doe+z@gmail.com", "")

	// Dots only count for Gmail: elsewhere they are a different mailbox.
	e.startOK("v.ictim@example.com", "")
	e.startOK("victim@example.net", "")
}

func TestCodeLimitPerIP(t *testing.T) {
	e := newEnv(t)
	// Different addresses from one client: 20 an hour, 40 a day.
	for i := range 20 {
		e.startOK(fmt.Sprintf("user%d@example.com", i), "")
	}
	e.startLimited("user20@example.com", "")

	e.clock.advance(61 * time.Minute)
	for i := 20; i < 40; i++ {
		e.startOK(fmt.Sprintf("user%d@example.com", i), "")
	}
	// An hour later the hourly allowance is back but the daily one is not.
	e.clock.advance(61 * time.Minute)
	e.startLimited("user40@example.com", "")
	if e.mails() != 40 {
		t.Fatalf("mails = %d, want 40", e.mails())
	}

	e.clock.advance(24 * time.Hour)
	e.startOK("user40@example.com", "")
}

func TestCodeLimitIPIsIndependentOfAddresses(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true})
	for i := range 20 {
		e.startOK(fmt.Sprintf("a%d@example.com", i), "203.0.113.7")
	}
	e.startLimited("fresh@example.com", "203.0.113.7")
	// Another client is not affected.
	e.startOK("fresh@example.com", "203.0.113.8")
	// A client-supplied X-Forwarded-For prefix cannot be used to dodge the
	// limit: the proxy appends the real address and only that one counts.
	e.startLimited("fresh2@example.com", "198.51.100.1, 203.0.113.7")
}

func TestCodeLimitPerNetworkStopsSteppingThroughASubnet(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true})
	// One request from each address of 203.0.113.0/24 passes the per-address
	// limits; the network's daily allowance of 120 ends it.
	for i := 1; i <= 120; i++ {
		e.startOK(fmt.Sprintf("n%d@example.com", i), fmt.Sprintf("203.0.113.%d", i))
	}
	e.startLimited("n121@example.com", "203.0.113.121")
	e.startLimited("n122@example.com", "203.0.113.200")
	// The neighbouring network is a different one.
	e.startOK("other@example.com", "203.0.114.1")
	e.clock.advance(25 * time.Hour)
	e.startOK("n123@example.com", "203.0.113.121")
}

func TestCodeLimitIPv6CountsTheWholeCustomerPrefix(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true})
	// An IPv6 customer owns a /64: stepping through its addresses is one client.
	for i := range 20 {
		e.startOK(fmt.Sprintf("v6-%d@example.com", i), fmt.Sprintf("2001:db8:1:2::%x", i+1))
	}
	e.startLimited("v6-x@example.com", "2001:db8:1:2:ffff::1")
	// The next /64 of the same /48 is another client but the same network.
	e.startOK("v6-y@example.com", "2001:db8:1:3::1")
	// IPv4 written as an IPv6 address is the same client as plain IPv4.
	e.startOK("m1@example.com", "::ffff:192.0.2.9")
	for i := 2; i <= 20; i++ {
		e.startOK(fmt.Sprintf("m%d@example.com", i), "192.0.2.9")
	}
	e.startLimited("m21@example.com", "::ffff:192.0.2.9")
}

func TestCodeLimitWithoutKnownIPIsStricterNotOff(t *testing.T) {
	// Behind the proxy but without a usable X-Forwarded-For (a broken proxy
	// setup, a direct request): the client is unknown. Such requests share one
	// allowance instead of being waved through.
	e := newEnvWith(t, envOptions{trustProxyHeaders: true})
	for i := range 20 {
		e.startOK(fmt.Sprintf("u%d@example.com", i), "")
	}
	e.startLimited("u20@example.com", "")
	e.startLimited("u21@example.com", "not-an-ip")
}

func TestCodeLimitForTheWholeServerPerDay(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true, mailDailyLimit: 3})
	// Three clients in three different networks, three different mailboxes.
	e.startOK("d1@example.com", "198.51.100.1")
	e.startOK("d2@example.com", "198.51.101.1")
	e.startOK("d3@example.com", "198.51.102.1")
	e.startLimited("d4@example.com", "198.51.103.1")
	if e.mails() != 3 {
		t.Fatalf("mails = %d, want 3", e.mails())
	}
	e.clock.advance(25 * time.Hour)
	e.startOK("d4@example.com", "198.51.103.1")
}

func TestRequestsTurnedAwayDoNotUseTheServerWideQuota(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true, mailDailyLimit: 25})
	for i := range 20 {
		e.startOK(fmt.Sprintf("w%d@example.com", i), "203.0.113.7")
	}
	for i := range 10 {
		e.startLimited(fmt.Sprintf("x%d@example.com", i), "203.0.113.7") // the client's own limit
	}
	// 5 of the server's 25 are left, so the 10 turned-away requests used none.
	for i := range 5 {
		e.startOK(fmt.Sprintf("y%d@example.com", i), "198.51.100.1")
	}
	e.startLimited("y5@example.com", "198.51.100.2")
}

func TestCodeGuessesAreBounded(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true})
	const email = "guess@example.com"
	const wrong = "000000"
	var guesses int
	// A code allows 5 wrong guesses and a new code is the only way to get more;
	// new codes are limited to 5 an hour per mailbox, whatever address the
	// requests come from. That caps guessing at 25 tries an hour.
	for i := 0; i < 5; i++ {
		e.startOK(email, fmt.Sprintf("198.51.100.%d", i+1))
		code := e.outbox.lastCode(t, email)
		guess := wrong
		if code == wrong {
			guess = "111111"
		}
		for j := 0; j < 8; j++ {
			r := e.verify(email, guess, fmt.Sprintf("203.0.113.%d", j+1))
			e.expect(r, http.StatusUnauthorized, "invalid_code")
			if j < 5 {
				guesses++
			}
		}
		// After 5 wrong tries the code is spent: the right one no longer works.
		e.expect(e.verify(email, code, "203.0.113.50"), http.StatusUnauthorized, "invalid_code")
	}
	e.startLimited(email, "198.51.100.77")
	if guesses != 25 {
		t.Fatalf("guesses = %d", guesses)
	}
}

func TestVerifyLimitPerIP(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true})
	const email = "check@example.com"
	e.startOK(email, "198.51.100.1")
	code := e.outbox.lastCode(t, email)

	// 60 code checks an hour from one client, then it is turned away, even with
	// the right code, and the code is not used up.
	for range 60 {
		e.expect(e.verify("nobody@example.com", "123456", "203.0.113.9"), http.StatusUnauthorized, "invalid_code")
	}
	e.expect(e.verify(email, code, "203.0.113.9"), http.StatusTooManyRequests, "rate_limited")
	// The same code works from another client (the throttled try did not cost an attempt).
	e.expect(e.verify(email, code, "203.0.113.10"), http.StatusOK, "")

	// A whole IPv6 /64 counts as one client.
	for i := range 60 {
		e.expect(e.verify("nobody@example.com", "123456", fmt.Sprintf("2001:db8:5:6::%x", i+1)), http.StatusUnauthorized, "invalid_code")
	}
	e.expect(e.verify("nobody@example.com", "123456", "2001:db8:5:6:1::1"), http.StatusTooManyRequests, "rate_limited")

	e.clock.advance(time.Hour)
	e.expect(e.verify("nobody@example.com", "123456", "203.0.113.9"), http.StatusUnauthorized, "invalid_code")
}

func TestVerifyLimitDoesNotLetGoogleSignInsBypassIt(t *testing.T) {
	e := newEnvWith(t, envOptions{trustProxyHeaders: true})
	for range 60 {
		e.expect(e.call("POST", "/v1/auth/google", "", map[string]any{"id_token": "bad", "device": android}, "X-Forwarded-For", "203.0.113.9"),
			http.StatusUnauthorized, "invalid_token")
	}
	e.expect(e.verify("nobody@example.com", "123456", "203.0.113.9"), http.StatusTooManyRequests, "rate_limited")
}
