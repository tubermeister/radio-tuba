package nowplaying

import (
	"testing"
	"time"

	"radio-tuba/internal/radio/library"
	"radio-tuba/internal/radio/playout"
)

func song(title string) playout.NowPlaying {
	return playout.NowPlaying{Song: library.Song{Title: title}, Started: time.Now()}
}

// isClosed reports whether ch is closed, without waiting.
func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// A new board shows nothing. The channel from Get closes on the next Set, and
// only then. A later Get shows the newest song, with a fresh channel, still
// open.
func TestBoard(t *testing.T) {
	b := New()
	np, changed := b.Get()
	if !np.Started.IsZero() {
		t.Errorf("new board shows %q; want nothing", np.Song.Title)
	}
	if isClosed(changed) {
		t.Fatal("closed before any Set")
	}

	b.Set(song("first"))
	b.Set(song("second"))
	if !isClosed(changed) {
		t.Fatal("still open after Set")
	}
	np, next := b.Get()
	if np.Song.Title != "second" {
		t.Errorf("board shows %q; want the newest, %q", np.Song.Title, "second")
	}
	if isClosed(next) {
		t.Error("the channel after a Set is already closed; it should wait for the next change")
	}
}
