package site

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/time/rate"
)

// The addresses in these tests are reserved for documentation (RFC 5737 and
// RFC 3849), so they can never belong to anyone real.

func TestVisitorKey(t *testing.T) {
	tests := []struct {
		remoteAddr string
		want       string // the key, as a prefix; empty if visitorKey should fail
	}{
		{"203.0.113.7:51234", "203.0.113.7/32"},
		// Two addresses in the same /64 are one visitor...
		{"[2001:db8:1:2:aaaa::1]:443", "2001:db8:1:2::/64"},
		{"[2001:db8:1:2:bbbb::9]:443", "2001:db8:1:2::/64"},
		// ...and the next /64 along is somebody else.
		{"[2001:db8:1:3::1]:443", "2001:db8:1:3::/64"},
		// An IPv4 address written the IPv6 way is the same visitor as the
		// plain one, not lumped in with every other IPv4 visitor.
		{"[::ffff:203.0.113.7]:80", "203.0.113.7/32"},
		{"", ""},
		{"nonsense", ""},
		{"2001:db8::1:443", ""}, // IPv6 needs brackets before a port
	}
	for _, tt := range tests {
		got, err := visitorKey(tt.remoteAddr)
		if tt.want == "" {
			if err == nil {
				t.Errorf("visitorKey(%q) = %v, want an error", tt.remoteAddr, got)
			}
			continue
		}
		if want := netip.MustParsePrefix(tt.want); err != nil || got != want {
			t.Errorf("visitorKey(%q) = %v, %v; want %v", tt.remoteAddr, got, err, want)
		}
	}
}

// Each visitor has a bucket of their own, which refills as time passes.
func TestVisitorsHaveTheirOwnBuckets(t *testing.T) {
	// synctest.Test runs the test in a "bubble" with a fake clock. It only
	// moves when everything in the bubble is waiting, so time.Sleep returns
	// at once, and the result never depends on how fast the computer is.
	synctest.Test(t, func(t *testing.T) {
		v := newVisitors(1, 3, 1) // a token a second, 3 at most
		alice := netip.MustParsePrefix("203.0.113.7/32")
		bob := netip.MustParsePrefix("198.51.100.9/32")

		for i := range 3 {
			if !v.allow(alice) {
				t.Fatalf("alice's request %d was turned away, but a new bucket holds 3", i+1)
			}
		}
		if v.allow(alice) {
			t.Fatal("alice's 4th request was let through from an empty bucket")
		}
		if !v.allow(bob) {
			t.Fatal("bob was turned away because of alice")
		}

		time.Sleep(time.Second) // one token back in alice's bucket
		if !v.allow(alice) {
			t.Fatal("alice was turned away after a second's refill")
		}
		if v.allow(alice) {
			t.Fatal("alice got 2 tokens from a second's refill, at 1 a second")
		}
	})
}

// Each visitor can hold only so many requests open, and giving one back
// makes room for another. No time passes here, so no bubble is needed.
func TestVisitorsHoldOnlySoManyOpen(t *testing.T) {
	v := newVisitors(1, 1, 2) // 2 open at most
	alice := netip.MustParsePrefix("203.0.113.7/32")
	bob := netip.MustParsePrefix("198.51.100.9/32")

	if !v.hold(alice) || !v.hold(alice) {
		t.Fatal("alice couldn't hold 2 open, with room for 2")
	}
	if v.hold(alice) {
		t.Fatal("alice held a 3rd open, with room for 2")
	}
	if !v.hold(bob) {
		t.Fatal("bob was turned away because of alice")
	}
	v.release(alice)
	if !v.hold(alice) {
		t.Fatal("alice gave one back, but couldn't open another")
	}
}

// Visitors are forgotten once they've gone quiet, and not before: their
// bucket has to be full again, and they must have nothing open.
func TestVisitorsForgetOnlyIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A token a minute, and a bucket holds 1: an empty bucket takes a
		// whole minute to fill.
		v := newVisitors(rate.Every(time.Minute), 1, 1)
		early := netip.MustParsePrefix("203.0.113.7/32")
		late := netip.MustParsePrefix("198.51.100.9/32")
		listening := netip.MustParsePrefix("192.0.2.1/32")
		someoneElse := netip.MustParsePrefix("192.0.2.2/32")

		v.allow(early)    // empty now; full again at 1m00s
		v.hold(listening) // a stream left playing; their bucket stays full
		time.Sleep(40 * time.Second)
		v.allow(late) // empty now; full again at 1m40s
		time.Sleep(30 * time.Second)

		// 1m10s: the first request after the minute is up sweeps.
		v.allow(someoneElse)
		if _, ok := v.byKey[early]; ok {
			t.Error("early had gone quiet, but wasn't forgotten")
		}
		if _, ok := v.byKey[late]; !ok {
			t.Fatal("late was forgotten with their bucket half full")
		}
		// Being kept means still being held to the limit.
		if v.allow(late) {
			t.Error("late was let through with half a token")
		}
		if _, ok := v.byKey[listening]; !ok {
			t.Fatal("listening was forgotten with a stream still open")
		}

		// Once their stream ends, they've gone quiet too.
		v.release(listening)
		time.Sleep(sweepEvery)
		v.allow(someoneElse)
		if _, ok := v.byKey[listening]; ok {
			t.Error("listening had gone quiet, but wasn't forgotten")
		}
	})
}

// newTestSite builds the real site, with radio standing in for the station,
// and returns a function that asks it for path from remoteAddr.
func newTestSite(t *testing.T, radio http.Handler) func(remoteAddr, path string) *httptest.ResponseRecorder {
	t.Helper()
	handler, err := New(Config{
		PostsDir: "web/content/posts",
		BaseURL:  "https://example.com",
		Logger:   slog.New(slog.DiscardHandler),
	}, radio)
	if err != nil {
		t.Fatal(err)
	}
	return func(remoteAddr, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = remoteAddr
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
}

// The whole site turns away a visitor who asks too often, and nobody else.
func TestNewLimitsHowOftenEachVisitorAsks(t *testing.T) {
	t.Chdir("../..") // New reads the templates and posts from the repo's top
	synctest.Test(t, func(t *testing.T) {
		get := newTestSite(t, http.NotFoundHandler())

		for i := range visitorBurst {
			if code := get("203.0.113.7:1000", "/").Code; code != http.StatusOK {
				t.Fatalf("request %d: got %d, want 200", i+1, code)
			}
		}
		// A new port is a new connection, from the same visitor.
		w := get("203.0.113.7:1001", "/")
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("request %d: got %d, want 429", visitorBurst+1, w.Code)
		}
		if w.Header().Get("Retry-After") == "" {
			t.Error("the 429 doesn't say when to retry")
		}
		if code := get("198.51.100.9:1000", "/").Code; code != http.StatusOK {
			t.Errorf("another visitor got %d, want 200", code)
		}
		if code := get("not an address", "/").Code; code != http.StatusOK {
			t.Errorf("a request with no address to go by got %d, want 200", code)
		}
	})
}

// The radio turns away a visitor holding too many requests open, and nobody
// else, until one of theirs ends.
func TestNewLimitsWhatEachVisitorHoldsOpen(t *testing.T) {
	t.Chdir("../..")
	synctest.Test(t, func(t *testing.T) {
		// A stand-in for the station: /stream stays open until the test
		// closes hangUp, like a listener's stream. Anything else answers
		// straight away.
		hangUp := make(chan struct{})
		get := newTestSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/stream" {
				<-hangUp
			}
		}))

		var streams sync.WaitGroup
		for range visitorMaxOpen {
			streams.Go(func() { get("203.0.113.7:1000", "/radio/stream") })
		}
		// Wait until every stream is open: synctest.Wait returns once every
		// other goroutine in the bubble is stuck, here waiting for hangUp.
		synctest.Wait()

		if code := get("203.0.113.7:1001", "/radio/now-playing").Code; code != http.StatusTooManyRequests {
			t.Errorf("one more than the limit: got %d, want 429", code)
		}
		if code := get("198.51.100.9:1000", "/radio/now-playing").Code; code != http.StatusOK {
			t.Errorf("another visitor got %d, want 200", code)
		}
		// Only the radio is counted, not pages.
		if code := get("203.0.113.7:1002", "/").Code; code != http.StatusOK {
			t.Errorf("a page, with their radio limit reached: got %d, want 200", code)
		}

		close(hangUp) // every stream ends
		streams.Wait()
		if code := get("203.0.113.7:1003", "/radio/now-playing").Code; code != http.StatusOK {
			t.Errorf("after their streams ended: got %d, want 200", code)
		}
	})
}
