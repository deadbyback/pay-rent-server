package auth

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// unknownClient is the key of requests whose IP could not be determined (for
// example a missing X-Forwarded-For behind the proxy). They share one bucket,
// so a broken proxy setup makes the limits stricter, never absent.
const unknownClient = "unknown"

// limiter is a fixed-window counter per key, kept in memory. One API
// instance runs at a time (pay-rent docs/BACKEND.md §13), so this is enough.
type limiter struct {
	limit  int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	buckets map[string]bucket
	calls   int
}

type bucket struct {
	start time.Time
	count int
}

func newLimiter(limit int, window time.Duration, now func() time.Time) *limiter {
	return &limiter{limit: limit, window: window, now: now, buckets: map[string]bucket{}}
}

// allow counts one event for key and reports whether it is within the limit.
// An empty key is a caller's bug and is limited like any other key, not
// waved through.
func (l *limiter) allow(key string) bool {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls++
	if l.calls%1000 == 0 {
		for k, b := range l.buckets {
			if now.Sub(b.start) >= l.window {
				delete(l.buckets, k)
			}
		}
	}

	b := l.buckets[key]
	if now.Sub(b.start) >= l.window {
		b = bucket{start: now}
	}
	if b.count >= l.limit {
		return false
	}
	b.count++
	l.buckets[key] = b
	return true
}

// clientKeys turns a client IP into the two keys that limits are counted by:
// the address itself and its network. An IPv6 client owns a whole /64, so the
// address key is the /64 and the network key is the /48; for IPv4 they are the
// address and its /24. Without them a script could step through a subnet (or
// the billions of addresses of one IPv6 customer) and start from a clean slate
// on every request.
func clientKeys(ip string) (addr, network string) {
	a, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return unknownClient, unknownClient
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		p, _ := a.Prefix(24)
		return a.String(), p.String()
	}
	host, _ := a.Prefix(64)
	wide, _ := a.Prefix(48)
	return host.String(), wide.String()
}

// emailLimitKey is the key a per-address limit is counted by. It folds the
// spellings that reach the same mailbox, so that one inbox cannot be given a
// fresh allowance by writing it differently: "+tag" suffixes (user+1@...,
// user+2@...) and, for Gmail, dots in the name and the googlemail.com domain.
// It is only a limit key; the address itself is used as typed (lower case)
// to send the code and to find the account.
func emailLimitKey(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at < 1 {
		return email
	}
	local, domain := email[:at], email[at+1:]
	if i := strings.IndexByte(local, '+'); i > 0 {
		local = local[:i]
	}
	if domain == "gmail.com" || domain == "googlemail.com" {
		domain = "gmail.com"
		local = strings.ReplaceAll(local, ".", "")
	}
	return local + "@" + domain
}
