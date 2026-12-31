package auth

import (
	"sync"
	"time"
)

// Limiter slows down password guessing through the application (network
// mode): after too many refused logins from an IP address, or from it for
// one login, further attempts are refused until the window passes. Attempts
// under way count too, so parallel guesses cannot slip past the limit.
type Limiter struct {
	mu       sync.Mutex
	fails    map[string][]time.Time
	running  map[string]int
	Window   time.Duration
	MaxIP    int
	MaxLogin int
	now      func() time.Time
}

// NewLimiter returns a limiter: 20 failures per IP address and 5 per IP
// address and login, in 15 minutes.
func NewLimiter() *Limiter {
	return &Limiter{fails: map[string][]time.Time{}, running: map[string]int{}, Window: 15 * time.Minute, MaxIP: 20, MaxLogin: 5, now: time.Now}
}

func (l *Limiter) count(key string) int {
	cut := l.now().Add(-l.Window)
	ts := l.fails[key]
	i := 0
	for i < len(ts) && ts[i].Before(cut) {
		i++
	}
	ts = ts[i:]
	if len(ts) == 0 {
		delete(l.fails, key)
	} else {
		l.fails[key] = ts
	}
	return len(ts) + l.running[key]
}

// Begin asks for one login attempt. If ok, the caller must call done with
// whether the server refused the login.
func (l *Limiter) Begin(ip, login string) (done func(refused bool), ok bool) {
	ipKey, loginKey := "ip:"+ip, "login:"+ip+"\x00"+login
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.count(ipKey) >= l.MaxIP || l.count(loginKey) >= l.MaxLogin {
		return nil, false
	}
	l.running[ipKey]++
	l.running[loginKey]++
	return func(refused bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, k := range []string{ipKey, loginKey} {
			if l.running[k]--; l.running[k] <= 0 {
				delete(l.running, k)
			}
			if refused {
				l.fails[k] = append(l.fails[k], l.now())
			}
		}
	}, true
}

// Sweep forgets old failures; call it periodically.
func (l *Limiter) Sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.fails {
		l.count(k)
	}
}
