package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"radio-tuba/internal/radio/broadcaster"
	"radio-tuba/internal/radio/library"
	"radio-tuba/internal/radio/nowplaying"
	"radio-tuba/internal/radio/playout"
)

// client gives up after 5 seconds, so a broken stream fails a test instead
// of hanging it. The timeout covers reading the body too.
var client = &http.Client{Timeout: 5 * time.Second}

// newTestServer starts a broadcaster and the public handler on a real local
// port. The returned function stops the broadcaster, as a shutdown would.
// Each configure function can change the Server before it starts; it's
// variadic (...), so tests that don't need any just leave it out.
func newTestServer(t *testing.T, configure ...func(*Server)) (*Server, *httptest.Server, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	audio := broadcaster.New(16, 2)
	go audio.Run(ctx)

	s := &Server{
		Audio:      audio,
		NowPlaying: nowplaying.New(),
		Logger:     slog.New(slog.DiscardHandler),
	}
	for _, c := range configure {
		c(s)
	}
	srv := httptest.NewServer(s.Public())
	t.Cleanup(func() {
		cancel()    // ends any open streams...
		srv.Close() // ...because Close waits for every handler to return
	})
	return s, srv, cancel
}

// Only the station's three routes exist, and only for GET. (The page is the
// blog's home page, so "/" here is a 404.)
func TestRoutes(t *testing.T) {
	_, srv, _ := newTestServer(t)

	tests := []struct {
		method, path string
		wantStatus   int
	}{
		{"GET", "/", http.StatusNotFound},
		{"GET", "/nothing-here", http.StatusNotFound},
		{"POST", "/stream", http.StatusMethodNotAllowed},
		{"POST", "/now-playing", http.StatusMethodNotAllowed},
		{"POST", "/art/caruso.jpg", http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			req, err := http.NewRequest(tt.method, srv.URL+tt.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			// On every response, errors included: securityHeaders wraps
			// the whole mux.
			if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
				t.Errorf("X-Frame-Options = %q, want DENY", got)
			}
		})
	}
}

func TestStream(t *testing.T) {
	s, srv, _ := newTestServer(t)
	// Published before anyone listens. The broadcaster keeps the last two,
	// so the listener should hear "def" and "ghi" first: the burst.
	for _, chunk := range []string{"abc", "def", "ghi"} {
		s.Audio.Publish([]byte(chunk))
	}

	resp, err := client.Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if got := resp.Header.Get("Content-Type"); got != "audio/mpeg" {
		t.Errorf("Content-Type = %q, want audio/mpeg", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}

	// Get has returned, so the headers have arrived, and the handler only
	// sends them after subscribing. So everything published from now on
	// reaches this listener, after the burst.
	for _, chunk := range []string{"jkl", "mno"} {
		s.Audio.Publish([]byte(chunk))
	}
	const want = "defghi" + "jklmno"
	got := make([]byte, len(want))
	if _, err := io.ReadFull(resp.Body, got); err != nil {
		t.Fatalf("reading the stream: %v", err)
	}
	if string(got) != want {
		t.Errorf("stream = %q, want %q (two chunks of history, then live)", got, want)
	}
}

// At shutdown the broadcaster closes every mailbox, so each stream handler
// returns and its response ends cleanly.
func TestStreamEndsWhenStationStops(t *testing.T) {
	s, srv, stop := newTestServer(t)
	resp, err := client.Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	// Once Publish returns, Run has the chunk, and it puts it in every
	// mailbox before it can notice the stop. A closed channel still hands
	// out what's in its buffer before reporting "closed", so the listener
	// is guaranteed to get these last words before the stream ends.
	s.Audio.Publish([]byte("last words"))
	stop()

	// ReadAll returns nil only on a clean end (EOF). A stream that never
	// ended would hit the client's timeout and return an error instead.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("stream didn't end cleanly: %v", err)
	}
	if string(body) != "last words" {
		t.Errorf("stream = %q, want %q", body, "last words")
	}
}

// caruso has a FileName, like every real song, so the tests can check that
// it never reaches the page.
var caruso = library.Song{
	Title:     "Vesti la giubba",
	Performer: "Enrico Caruso",
	Year:      1904,
	FileName:  "/srv/radio/originals/caruso.wav",
	Art:       "caruso.jpg",
}

// openNowPlaying connects to /now-playing and returns a reader for its
// events.
func openNowPlaying(t *testing.T, srv *httptest.Server) *bufio.Reader {
	t.Helper()
	resp, err := client.Get(srv.URL + "/now-playing")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", got)
	}
	return bufio.NewReader(resp.Body)
}

// nextEvent reads up to the next "data:" line and decodes its JSON. It also
// checks that nothing private was sent.
func nextEvent(t *testing.T, events *bufio.Reader) map[string]any {
	t.Helper()
	for {
		line, err := events.ReadString('\n')
		if err != nil {
			t.Fatalf("reading an event: %v", err)
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue // the blank line that ends each event
		}
		if strings.Contains(data, caruso.FileName) {
			t.Errorf("event contains the song's file path: %s", data)
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			t.Fatalf("event isn't JSON: %v: %s", err, data)
		}
		return event
	}
}

// Someone who opens the page mid-song learns what's playing straight away,
// not only when the next song starts.
func TestNowPlayingLateJoiner(t *testing.T) {
	s, srv, _ := newTestServer(t)
	s.NowPlaying.Set(playout.NowPlaying{Song: caruso, Started: time.Now()})

	events := openNowPlaying(t, srv)
	first := nextEvent(t, events)
	if first["title"] != caruso.Title || first["performer"] != caruso.Performer || first["year"] != 1904.0 {
		t.Errorf("first event = %v; want %s by %s, 1904", first, caruso.Title, caruso.Performer)
	}
	if first["art"] != caruso.Art {
		t.Errorf("first event's art = %v; want %q", first["art"], caruso.Art)
	}

	// The first event arrived, so the handler is now waiting for a change.
	s.NowPlaying.Set(playout.NowPlaying{Song: library.Song{Title: "Stars and Stripes Forever"}, Started: time.Now()})
	second := nextEvent(t, events)
	if second["title"] != "Stars and Stripes Forever" {
		t.Errorf("second event = %v; want the new song", second)
	}
	// This song has no photo, so the page must not be told one's coming.
	if art, ok := second["art"]; ok {
		t.Errorf("second event's art = %v; want none", art)
	}
}

// Label photos are served only by the names they're listed under: not
// another file in the same folder, and not a path that climbs out of it.
func TestArt(t *testing.T) {
	dir := t.TempDir()
	photo := []byte("\xff\xd8\xff a JPEG starts with these bytes")
	listed := filepath.Join(dir, "caruso.jpg")
	unlisted := filepath.Join(dir, "unlisted.jpg")
	for _, path := range []string{listed, unlisted} {
		if err := os.WriteFile(path, photo, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, srv, _ := newTestServer(t, func(s *Server) {
		s.Art = map[string]string{"caruso.jpg": listed}
	})

	resp, err := client.Get(srv.URL + "/art/caruso.jpg")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, photo) {
		t.Errorf("GET /art/caruso.jpg = %d, %q; want 200 and the photo", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", got)
	}
	if got := resp.Header.Get("Cache-Control"); !strings.Contains(got, "max-age") {
		t.Errorf("Cache-Control = %q; want browsers allowed to keep it", got)
	}

	for _, path := range []string{
		"/art/unlisted.jpg", // in the same folder, but not listed
		"/art/..%2Fapi.go",  // an escaped "../api.go"
		"/art/",             // no name at all
	} {
		resp, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
}

// Before the first song starts there's nothing to send. The page hears
// nothing until it does.
func TestNowPlayingWaitsForFirstSong(t *testing.T) {
	s, srv, _ := newTestServer(t)
	events := openNowPlaying(t, srv)

	s.NowPlaying.Set(playout.NowPlaying{Song: caruso, Started: time.Now()})
	if event := nextEvent(t, events); event["title"] != caruso.Title {
		t.Errorf("event = %v; want %s", event, caruso.Title)
	}
}

// A new listener's stream starts at the first frame header in their first
// chunk, so their player recognises MP3 at once. Only the first chunk is
// trimmed: the rest carry on from it byte for byte. (TestStream covers
// chunks with no header at all, which are sent unchanged.)
func TestStreamStartsOnAFrame(t *testing.T) {
	s, srv, _ := newTestServer(t)
	header := "\xff\xfb\x90\xc4"
	s.Audio.Publish([]byte("end of a frame" + header + "first frame"))
	s.Audio.Publish([]byte("rest of it" + header + "second frame"))

	resp, err := client.Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	s.Audio.Publish([]byte("live"))

	want := header + "first frame" + "rest of it" + header + "second frame" + "live"
	got := make([]byte, len(want))
	if _, err := io.ReadFull(resp.Body, got); err != nil {
		t.Fatalf("reading the stream: %v", err)
	}
	if string(got) != want {
		t.Errorf("stream = %q\nwant     %q", got, want)
	}
}

// listen opens /stream and returns the response, closing it when the test
// ends. A full station answers 503, so the caller checks the status.
func listen(t *testing.T, srv *httptest.Server) *http.Response {
	t.Helper()
	resp, err := client.Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// Past MaxListeners, the station turns people away, and a place comes back
// when a listener leaves.
func TestStreamTurnsListenersAwayWhenFull(t *testing.T) {
	_, srv, _ := newTestServer(t, func(s *Server) { s.MaxListeners = 1 })

	first := listen(t, srv)
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first listener: status %d, want 200", first.StatusCode)
	}

	second := listen(t, srv)
	if second.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("second listener: status %d, want 503 (station full)", second.StatusCode)
	}
	if got := second.Header.Get("Retry-After"); got != retryAfter {
		t.Errorf("Retry-After = %q, want %q", got, retryAfter)
	}

	// The first listener leaves. The server doesn't hear about it at once:
	// it notices the closed connection, cancels the request's context, and
	// only then does the handler return and give its place back. So keep
	// trying for a while instead of expecting a place straight away.
	first.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp := listen(t, srv)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still full 3 s after the only listener left: their place was never given back")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// With MaxListeners left at 0, there's no limit at all.
func TestStreamHasNoLimitByDefault(t *testing.T) {
	_, srv, _ := newTestServer(t)
	for i := range 3 {
		if resp := listen(t, srv); resp.StatusCode != http.StatusOK {
			t.Errorf("listener %d: status %d, want 200", i+1, resp.StatusCode)
		}
	}
}
