package manager

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	adminLoginPerClientLimit  = 5
	adminLoginPerClientWindow = 5 * time.Minute

	adminLoginGlobalLimit  = 30
	adminLoginGlobalWindow = time.Minute

	adminLoginMaxConcurrent = 2
	adminLoginMaxClients    = 1024
)

// adminLoginLimiter limits authentication attempts before
// Argon2id verification. One instance must be shared by
// all administrator login requests for a Manager process.
//
// This in-memory protection resets on Manager restart.
// It is defense in depth, not a substitute for restricting
// network access or for a persistent abuse-control system.
type adminLoginLimiter struct {
	mu sync.Mutex

	perClient map[string][]time.Time
	global    []time.Time
	active    int
}

func newAdminLoginLimiter() *adminLoginLimiter {
	return &adminLoginLimiter{
		perClient: make(map[string][]time.Time),
	}
}

// adminLoginClientKey uses the actual network peer address.
// Never derive this value from a client-supplied forwarding
// header unless a trusted reverse-proxy boundary exists.
func adminLoginClientKey(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return "unknown"
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "unknown"
	}

	addr = addr.WithZone("").Unmap()

	if addr.Is6() {
		// Group IPv6 clients by /64 to limit trivial
		// address rotation within the same subnet.
		addr = netip.PrefixFrom(addr, 64).
			Masked().
			Addr()
	}

	return addr.String()
}

func pruneAdminLoginAttempts(
	attempts []time.Time,
	cutoff time.Time,
	now time.Time,
) []time.Time {
	kept := attempts[:0]

	for _, attemptedAt := range attempts {
		if attemptedAt.After(cutoff) &&
			!attemptedAt.After(now) {
			kept = append(kept, attemptedAt)
		}
	}

	return kept
}

// Acquire records one admitted login attempt and reserves
// one concurrent Argon2id verification slot.
//
// A successful caller MUST call release after processing
// the login, whether authentication succeeds or fails.
//
// Denied attempts do not extend the rate-limit window.
func (l *adminLoginLimiter) Acquire(
	remoteAddr string,
	now time.Time,
) (release func(), allowed bool) {
	if l == nil || now.IsZero() {
		return nil, false
	}

	now = now.UTC()
	key := adminLoginClientKey(remoteAddr)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.global = pruneAdminLoginAttempts(
		l.global,
		now.Add(-adminLoginGlobalWindow),
		now,
	)

	clientAttempts := pruneAdminLoginAttempts(
		l.perClient[key],
		now.Add(-adminLoginPerClientWindow),
		now,
	)

	if len(clientAttempts) == 0 {
		delete(l.perClient, key)
	} else {
		l.perClient[key] = clientAttempts
	}

	if len(l.global) >= adminLoginGlobalLimit ||
		len(clientAttempts) >= adminLoginPerClientLimit ||
		l.active >= adminLoginMaxConcurrent {
		return nil, false
	}

	if _, exists := l.perClient[key]; !exists &&
		len(l.perClient) >= adminLoginMaxClients {

		// Only scan all client buckets if the map reaches
		// its memory limit.
		cutoff := now.Add(-adminLoginPerClientWindow)

		for client, attempts := range l.perClient {
			recent := pruneAdminLoginAttempts(
				attempts,
				cutoff,
				now,
			)

			if len(recent) == 0 {
				delete(l.perClient, client)
			} else {
				l.perClient[client] = recent
			}
		}

		if len(l.perClient) >= adminLoginMaxClients {
			return nil, false
		}
	}

	l.perClient[key] = append(clientAttempts, now)
	l.global = append(l.global, now)
	l.active++

	// sync.Once prevents accidental double release.
	var once sync.Once

	release = func() {
		once.Do(func() {
			l.mu.Lock()
			l.active--
			l.mu.Unlock()
		})
	}

	return release, true
}
