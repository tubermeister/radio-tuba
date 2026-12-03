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

// Public holds what the station's public handlers need. Fill in its
// fields, then hand Handler() to an http.Server.
type Public struct {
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
	// there's no limit. Made by Handler.
	slots chan struct{}
}

// onAir is what the page is told about the song playing. It's a separate
// type so that only these fields are ever sent: library.Song also holds the
// WAV's path on the server, which is nobody else's business.
type onAir struct {
	Title     string    `json:"title"`
	Performer string    `json:"performer"`
	Year      int       `json:"year,omitempty"` // left out for a note from the host
	Source    string    `json:"source"`         // where the recording came from
	Started   time.Time `json:"started"`
	// The label photo's name, for /art/{name}. Left out if there isn't one.
	Art string `json:"art,omitempty"`
}

// Handler returns the handler for the station's routes: /stream,
// /now-playing and /art/{name}. Any other path is a 404. It doesn't know
// where on the site it's mounted: the blog takes its prefix off the path
// before passing requests on. Security headers are the site's job too: it
// sets them on everything it serves, the radio included.
func (p *Public) Handler() http.Handler {
	if p.Logger == nil {
		p.Logger = slog.Default() // calling Info on a nil *slog.Logger panics
	}
	// made here before any request can arrive
	if p.MaxListeners > 0 {
		p.slots = make(chan struct{}, p.MaxListeners)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stream", p.stream)
	mux.HandleFunc("GET /now-playing", p.nowPlaying)
	mux.HandleFunc("GET /art/{name}", p.art)
	return mux
}

// art serves one record label photo. The name from the URL is only ever
// looked up in p.Art, never used as a path itself, so a request for
// "../../.env" just isn't found.
func (p *Public) art(w http.ResponseWriter, r *http.Request) {
	path, ok := p.Art[r.PathValue("name")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	// a photo never changes under the same name, so browsers may keep it for
	// a day without asking again
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, path)
}

// stream sends the live MP3 stream to one listener until they hang up, fall
// too far behind, or the station shuts down.
func (p *Public) stream(w http.ResponseWriter, r *http.Request) {
	if refuseHead(w, r) {
		return
	}
	// once headers are set the status is fixed so have to do this before anyything else
	// sending on nil blocks forever, but Handler() should have made it already
	if p.slots != nil {
		select {
		// with default so try but don't wait
		case p.slots <- struct{}{}:
			// if there's space then add a struct that represents a listener
			// but also defer the place being given back so the station doesn't fill up
			// with ghosts

			defer func() { <-p.slots }()
		default:
			p.Logger.Warn("station full, listener turned away", "remote", r.RemoteAddr, "max", p.MaxListeners)
			w.Header().Set("Retry-After", retryAfter)
			http.Error(w, "The station is full. Please try again in a minute.", http.StatusServiceUnavailable)
			return
		}
	}

	chunks, leave := p.Audio.Subscribe()
	// again defer so that the listener leaves no matter what
	defer leave()
	p.Logger.Info("listener joined", "remote", r.RemoteAddr)
	defer p.Logger.Info("listener left", "remote", r.RemoteAddr)

	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store") // live, never cache
	rc := http.NewResponseController(w)

	// send the headers now rather than with the first chunk, so the
	// listener's player knows straight away that it's connected
	// writing no bytes still sends them.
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
				// first chunk almost always starts partway through an
				// MP3 frame, and players are slow to recognise a stream
				// that does
				// so start the listener at the first frame header then everything
				// else from now on don't bother

				if i := audio.FirstFrame(chunk); i > 0 {
					chunk = chunk[i:]
				}
			}
			if err := writeAndFlush(rc, w, chunk); err != nil {
				return // they hung up or their connection stalled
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
func (p *Public) nowPlaying(w http.ResponseWriter, r *http.Request) {
	if refuseHead(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	if err := writeAndFlush(rc, w, nil); err != nil {
		return
	}

	ticker := time.NewTicker(keepAlive)
	defer ticker.Stop()

	for {
		np, changed := p.NowPlaying.Get()
		// started is zero until the first song begins: nothing to say yet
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
				p.Logger.Error("encoding now playing", "error", err)
				return
			}
			// an event is "data: " and the message, ended by a blank line
			if err := writeAndFlush(rc, w, fmt.Appendf(nil, "data: %s\n\n", data)); err != nil {
				return
			}
		}

		select {
		case <-changed:
			// a new song, go round again and send it
		case <-ticker.C:
			// quiet for a while, go round and send the same song again
			// page just shows it again, and the connection stays open
		case <-r.Context().Done():
			return // they left, or the station is shutting down
		}
	}
}

// refuseHead turns away a HEAD request, and reports whether it did. The
// router sends HEAD to GET routes, and for a HEAD the server throws away
// everything written instead of sending it, so writes never block. Neither
// the write deadline nor the broadcaster would ever end it: it would last
// as long as the connection, on /stream holding a listener's place.
func refuseHead(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodHead {
		return false
	}
	// a 405 has to say which methods are allowed
	w.Header().Set("Allow", http.MethodGet)
	w.WriteHeader(http.StatusMethodNotAllowed)
	return true
}

// writeAndFlush writes data to one listener and sends it on its way.
func writeAndFlush(rc *http.ResponseController, w io.Writer, data []byte) error {
	// have to move the deadline else would get cut off after 15 seconds

	if err := rc.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	// Go buffers what a handler writes, and sends it when the buffer fills
	// or the handler returns. A stream never returns, so send it now

	err := rc.Flush()
	if err != nil {
		return err
	}
	err = rc.SetWriteDeadline(time.Time{})
	if err != nil {
		return err
	}
	return nil
}
