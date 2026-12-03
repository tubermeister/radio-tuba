package site

import (
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Every visitor has limits of their own, so a visitor who asks too much is
// turned away without anyone else noticing. (With one limit shared by
// everyone, a single visitor could use it up for the whole site.) There are
// two:
//
//   - How often they can ask, for anything at all. Each visitor has a bucket
//     of tokens. Every request takes one, and the bucket slowly refills, up
//     to a limit. Once it's empty, they wait for it to refill.
//   - How many radio requests they can hold open at once. The stream and
//     now playing stay open for as long as someone listens, so even a few
//     requests a second would otherwise pile up into thousands held open.
const (
	// visitorRate is how many requests a second a visitor can keep up for
	// as long as they like. Each click on a link is one request.
	visitorRate = 10

	// visitorBurst is how many requests a visitor can make all at once. A
	// first visit makes about 8: the page, two scripts, two fonts, the
	// favicon, now playing and a label photo.
	visitorBurst = 100

	// visitorMaxOpen is how many radio requests a visitor can hold open at
	// once. Every tab on the site holds one (now playing), and the tab
	// that's playing holds a second (the stream), so this leaves room for a
	// few people sharing an address, with a tab or two each. Label photos
	// count too, but only for the moment one takes to send.
	visitorMaxOpen = 10

	// sweepEvery is how often visitors who have gone quiet are forgotten,
	// so the list of visitors doesn't grow forever.
	sweepEvery = time.Minute
)

// visitors keeps the limits of each visitor seen recently.
type visitors struct {
	rate    rate.Limit // how fast each bucket refills, in tokens a second
	burst   int        // how many tokens a bucket holds; a new one starts full
	maxOpen int        // how many requests each visitor can hold open

	// mu guards the fields below it. Each request is handled in a goroutine
	// of its own, and they all come through here. A map can't be used from
	// two goroutines at once: Go stops the whole program with "concurrent
	// map writes" if it catches that happening.
	mu        sync.Mutex
	byKey     map[netip.Prefix]*visitor
	lastSweep time.Time
}

// visitor is where one visitor stands against their limits.
type visitor struct {
	bucket *rate.Limiter // their tokens, for how often they can ask
	open   int           // how many radio requests they're holding open
}

// newVisitors makes a visitors with nobody in it yet.
func newVisitors(r rate.Limit, burst, maxOpen int) *visitors {
	return &visitors{
		rate:      r,
		burst:     burst,
		maxOpen:   maxOpen,
		byKey:     make(map[netip.Prefix]*visitor),
		lastSweep: time.Now(),
	}
}

// limitRate turns a visitor away with 429 Too Many Requests once their
// bucket is empty. A request that's turned away never reaches next, so it
// costs almost nothing.
//
// It goes by r.RemoteAddr, the address at the other end of the connection,
// and so does limitOpen.
func (v *visitors) limitRate(next http.Handler) http.Handler {
	// will wrap this around the mux
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, err := visitorKey(r.RemoteAddr)

		if err == nil && !v.allow(key) {

			w.Header().Set("Retry-After", "1") // polite programs can wait
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// limitOpen turns a visitor away with 429 Too Many Requests while they
// already hold maxOpen requests open through it. It goes in front of the
// radio, ahead of the station's own limit on listeners, so one visitor can't
// take every place at the station, and someone turned away here never takes
// a place at all.
func (v *visitors) limitOpen(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, err := visitorKey(r.RemoteAddr)
		if err == nil { // not over TCP otherwise, as in limitRate
			if !v.hold(key) {
				// 429, not the 503 a full station gets: this visitor is
				// asking too much, but there's room for everyone else.
				w.Header().Set("Retry-After", "60")
				http.Error(w, "Too many radio connections open from your address.", http.StatusTooManyRequests)
				return
			}
			// deferred, so the place is given back however next ends
			defer v.release(key)
		}
		next.ServeHTTP(w, r)
	})
}

// visitorKey works out whose limits a request counts against, from its
// RemoteAddr: "203.0.113.7:51234", or "[2001:db8::1]:51234" for IPv6.
//
// The port is dropped: the visitor's computer picks a new one for every
// connection, so keeping it would give each connection fresh limits.
//
// An IPv4 address is one visitor. For IPv6, it's the first half of the
// address, the /64. Every home or phone network is given at least a /64,
// and devices keep moving to new random addresses inside it for privacy,
// so going by the whole address would hand out fresh limits on request.
func visitorKey(remoteAddr string) (netip.Prefix, error) {
	// ip addys are suprisingly complicado so net.SplitHostPort does heavy lifting

	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return netip.Prefix{}, err
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Prefix{}, err
	}
	// turn ipv6-ified ipv4 back into ipv4 again
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.Prefix(32) // whole address
	}
	// first 64 bits, with the rest set to zero, so every address in the
	// same /64 gives the same key, needed in case ipv6 client uses full range maliciously
	return addr.Prefix(64)
}

// allow takes a token from key's bucket, and reports whether there was one
// to take. Once a minute, it first forgets the visitors who have gone quiet.
func (v *visitors) allow(key netip.Prefix) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	// read the clock while holding the lock, so each bucket is only ever
	// told about times later than the ones before
	now := time.Now()

	if now.Sub(v.lastSweep) >= sweepEvery {
		v.forgetIdle(now)
		v.lastSweep = now
	}
	return v.get(key).bucket.AllowN(now, 1)
}

// hold counts one more request open for key, and reports whether they had
// room for it. Every hold that reports true must be matched by a release.
func (v *visitors) hold(key netip.Prefix) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	vis := v.get(key)
	if vis.open >= v.maxOpen {
		return false
	}
	vis.open++
	return true
}

// release gives back a request that hold counted.
func (v *visitors) release(key netip.Prefix) {
	v.mu.Lock()
	defer v.mu.Unlock()
	// Always there: forgetIdle never forgets anyone holding a request open.
	v.byKey[key].open--
}

// get returns key's visitor, adding them if they're new. A new visitor
// starts with a full bucket and nothing open. The caller must hold v.mu.
func (v *visitors) get(key netip.Prefix) *visitor {
	vis, ok := v.byKey[key]
	if !ok {
		vis = &visitor{bucket: rate.NewLimiter(v.rate, v.burst)}
		v.byKey[key] = vis
	}
	return vis
}

// forgetIdle forgets every visitor who has gone quiet: their bucket has
// filled up again, and they have nothing open. That makes no difference to
// them, because it's just how a new visitor starts: if they come back, they
// get what they'd have had anyway. So being forgotten can never let anyone
// off a limit.
//
// Someone still holding a request open has to be kept, even with a full
// bucket. When that request ended, release would find nobody there, or a
// newer entry for them and take one off a count that never included it, so
// they could then hold more than maxOpen.
//
// The caller must hold v.mu.
func (v *visitors) forgetIdle(now time.Time) {
	for key, vis := range v.byKey {
		// can del from map when ranging
		if vis.open == 0 && vis.bucket.TokensAt(now) >= float64(v.burst) {
			delete(v.byKey, key)
		}
	}
}
