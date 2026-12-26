package platform

import (
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Limiter counts calls per key in fixed windows. It is held in memory, so a
// restart forgets the counts.
type Limiter struct {
	per   time.Duration
	mutex sync.Mutex
	seen  map[string]window
	swept time.Time
}

type window struct {
	start time.Time
	count int
}

// NewLimiter counts over windows of the given length.
func NewLimiter(per time.Duration) *Limiter { return &Limiter{per: per, seen: map[string]window{}} }

// Allow records one call and reports whether key is still within max, and if
// not, how long until its window ends.
func (l *Limiter) Allow(key string, max int, now time.Time) (bool, time.Duration) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if now.Sub(l.swept) > l.per {
		for k, w := range l.seen {
			if now.Sub(w.start) >= l.per {
				delete(l.seen, k)
			}
		}
		l.swept = now
	}
	w := l.seen[key]
	if now.Sub(w.start) >= l.per {
		w = window{start: now}
	}
	w.count++
	l.seen[key] = w
	return w.count <= max, l.per - now.Sub(w.start)
}

// Over reports whether key has already had max calls in this window, without
// counting one, and if so how long until the window ends.
func (l *Limiter) Over(key string, max int, now time.Time) (bool, time.Duration) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	w := l.seen[key]
	return w.count >= max && now.Sub(w.start) < l.per, l.per - now.Sub(w.start)
}

// TooMany refuses a call with 429, saying when to try again.
func (r *Request) TooMany(wait time.Duration, message string) error {
	r.W.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	return Errorf(http.StatusTooManyRequests, "%s", message)
}
