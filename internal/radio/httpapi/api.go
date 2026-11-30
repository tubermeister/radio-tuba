// Package httpapi is the station's web side: the live stream, and what's
// playing on it. The page that plays them is the blog's home page.
package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"radio-tuba/internal/radio/audio"
	"radio-tuba/internal/radio/broadcaster"
	"radio-tuba/internal/radio/nowplaying"
)

const (
	// writeTimeout is how long each write to a listener may take. A
	// listener whose connection has stalled is cut off after this long,
	// instead of tying up their handler forever.
	writeTimeout = 15 * time.Second

	// keepAlive is how often /now-playing sends something even when the
	// song hasn't changed. Proxies and browsers may close a connection that
	// has been silent for too long.
	keepAlive = 20 * time.Second

	// retryAfter is how many seconds someone turned away from a full
	// station is told to wait before trying again.
	retryAfter = "60"
)

// Server holds what the handlers need. Fill in its fields, then hand
// Public() to an http.Server.
type Server struct {
	Audio      *broadcaster.AudioBroadcaster
	NowPlaying *nowplaying.Board
	Logger     *slog.Logger

	// MaxListeners is how many streams can play at once. Anyone past it is
	// told the station is full, so a crowd can't use up all of the server's
	// bandwidth, or make the sound stutter for everyone already listening.
	// 0 means no limit.
	MaxListeners int

	// Art maps each label photo's name, as the page asks for it, to the
	// file's path on the server. Only these files are served, so no request
	// can reach any other file, whatever name it asks for.
	Art map[string]string

	// slots holds one value for each stream playing: a semaphore. A stream
	// can only start if there's room to put a value in. It's nil when
	// there's no limit. Made by Public.
	slots chan struct{}
}

// onAir is what the page is told about the song playing. It's a separate
// type so that only these fields are ever sent: library.Song also holds the
// WAV's path on the server, which is nobody else's business.
type onAir struct {
	Title     string    `json:"title"`
	Performer string    `json:"performer"`
	Year      int       `json:"year"`
	Source    string    `json:"source"` // where the recording came from
	Started   time.Time `json:"started"`
	// The label photo's name, for /art/{name}. Left out if there isn't one.
	Art string `json:"art,omitempty"`
}

// Public returns the handler for the station's routes: /stream,
// /now-playing and /art/{name}. Any other path is a 404. It doesn't know
// where on the site it's mounted: the blog takes its prefix off the path
// before passing requests on.
func (s *Server) Public() http.Handler {
	if s.Logger == nil {
		s.Logger = slog.Default() // calling Info on a nil *slog.Logger panics
	}
	// Made here, once, before any request can arrive. The struct{} values
	// take no memory: only how many there are matters.
	if s.MaxListeners > 0 {
		s.slots = make(chan struct{}, s.MaxListeners)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stream", s.stream)
	mux.HandleFunc("GET /now-playing", s.nowPlaying)
	mux.HandleFunc("GET /art/{name}", s.art)
	return securityHeaders(mux)
}

// art serves one record label photo. The name from the URL is only ever
// looked up in s.Art, never used as a path itself, so a request for
// "../../.env" just isn't found.
func (s *Server) art(w http.ResponseWriter, r *http.Request) {
	path, ok := s.Art[r.PathValue("name")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	// A photo never changes under the same name, so browsers may keep it for
	// a day without asking again. It comes round every few songs.
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, path)
}

// stream sends the live MP3 stream to one listener until they hang up, fall
// too far behind, or the station shuts down.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	// Take a place before doing anything else. A refusal has to go out
	// before any other header (once the headers are sent, the status is
	// fixed at 200), and a listener who's turned away should never reach
	// the broadcaster.
	//
	// The nil check matters: sending on a nil channel blocks forever, so in
	// a select it would always fall through to default, and with no limit
	// set, everyone would be turned away.
	if s.slots != nil {
		select {
		case s.slots <- struct{}{}:
			// Deferred, so the place is given back however this handler
			// ends. One missed path would lose a place for good, and the
			// station would slowly fill up with listeners who aren't there.
			defer func() { <-s.slots }()
		default:
			s.Logger.Warn("station full, listener turned away", "remote", r.RemoteAddr, "max", s.MaxListeners)
			w.Header().Set("Retry-After", retryAfter)
			http.Error(w, "The station is full. Please try again in a minute.", http.StatusServiceUnavailable)
			return
		}
	}

	chunks, leave := s.Audio.Subscribe()
	// Deferred, so it runs however the loop below ends.
	defer leave()
	s.Logger.Info("listener joined", "remote", r.RemoteAddr)
	defer s.Logger.Info("listener left", "remote", r.RemoteAddr)

	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store") // live: never cache
	rc := http.NewResponseController(w)

	// Send the headers now rather than with the first chunk, so the
	// listener's player knows straight away that it's connected. Writing
	// no bytes still sends them.
	if err := writeAndFlush(rc, w, nil); err != nil {
		return
	}

	first := true
	for {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				return // dropped for falling behind, or the station is stopping
			}
			if first {
				first = false
				// The first chunk almost always starts partway through an
				// MP3 frame, and players are slow to recognise a stream
				// that does: Chrome waits for 128 KiB, about 5 seconds
				// here. So start this listener at the first frame header.
				// Every later chunk carries on exactly where the one before
				// it ended, so only the first needs this. If there's no
				// header (a song's short last chunk, say), send the chunk
				// unchanged: a slow start beats no start.
				if i := audio.FirstFrame(chunk); i > 0 {
					chunk = chunk[i:]
				}
			}
			if err := writeAndFlush(rc, w, chunk); err != nil {
				return // they hung up, or their connection stalled
			}
		case <-r.Context().Done():
			return // they hung up between chunks
		}
	}
}

// nowPlaying tells the page what's on air, as Server-Sent Events: one
// "data:" line of JSON straight away, then another each time the song
// changes. The browser's EventSource reads them, and reconnects by itself
// if the connection drops.
func (s *Server) nowPlaying(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	if err := writeAndFlush(rc, w, nil); err != nil {
		return
	}

	ticker := time.NewTicker(keepAlive)
	defer ticker.Stop()

	for {
		np, changed := s.NowPlaying.Get()
		// Started is zero until the first song begins: nothing to say yet.
		if !np.Started.IsZero() {
			data, err := json.Marshal(onAir{
				Title:     np.Song.Title,
				Performer: np.Song.Performer,
				Year:      np.Song.Year,
				Source:    np.Song.Source,
				Started:   np.Started,
				Art:       np.Song.Art,
			})
			if err != nil {
				s.Logger.Error("encoding now playing", "error", err)
				return
			}
			// An event is "data: " and the message, ended by a blank line.
			if err := writeAndFlush(rc, w, fmt.Appendf(nil, "data: %s\n\n", data)); err != nil {
				return
			}
		}

		select {
		case <-changed:
			// A new song: go round again and send it.
		case <-ticker.C:
			// Quiet for a while: go round and send the same song again.
			// The page just shows it again, and the connection stays open.
		case <-r.Context().Done():
			return // they left, or the station is shutting down
		}
	}
}

// writeAndFlush writes data to one listener and sends it on its way.
func writeAndFlush(rc *http.ResponseController, w io.Writer, data []byte) error {
	// The server's WriteTimeout counts from the start of the response, so on
	// its own it would end every stream after 15 seconds. Moving the
	// deadline before each write makes it a limit on each write instead.
	if err := rc.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	// Go buffers what a handler writes, and sends it when the buffer fills
	// or the handler returns. A stream never returns, so send it now.
	return rc.Flush()
}

// securityHeaders wraps a handler, adding headers that tell browsers to be
// stricter with everything it serves.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Trust the Content-Type we send; never guess from the contents.
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Don't let other sites show these pages inside a frame of their
		// own, where they could trick people into clicking (clickjacking).
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}
