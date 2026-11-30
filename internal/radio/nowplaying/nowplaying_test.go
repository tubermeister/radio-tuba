package nowplaying

import (
	"sync"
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

func TestEmptyBoard(t *testing.T) {
	np, changed := New().Get()
	if !np.Started.IsZero() {
		t.Errorf("new board shows %q; want nothing", np.Song.Title)
	}
	if isClosed(changed) {
		t.Error("new board's channel is already closed; nothing has changed")
	}
}

func TestSetReplacesSong(t *testing.T) {
	b := New()
	b.Set(song("first"))
	b.Set(song("second"))
	if np, _ := b.Get(); np.Song.Title != "second" {
		t.Errorf("board shows %q; want the newest, %q", np.Song.Title, "second")
	}
}

// The channel from Get closes on the next Set, and only then. The one from
// a later Get is a fresh channel, still open.
func TestChangedClosesOnSet(t *testing.T) {
	b := New()
	_, changed := b.Get()
	if isClosed(changed) {
		t.Fatal("closed before any Set")
	}
	b.Set(song("first"))
	if !isClosed(changed) {
		t.Fatal("still open after Set")
	}
	if _, next := b.Get(); isClosed(next) {
		t.Error("the channel after a Set is already closed; it should wait for the next change")
	}
}

// One Set wakes every watcher at once, however many there are. That's what
// closing a channel does, and what a send can't.
func TestSetWakesEveryWatcher(t *testing.T) {
	b := New()
	const watchers = 50
	var ready, woken sync.WaitGroup
	ready.Add(watchers)
	woken.Add(watchers)
	for range watchers {
		go func() {
			_, changed := b.Get()
			ready.Done()
			<-changed
			woken.Done()
		}()
	}
	ready.Wait() // every watcher has its channel
	b.Set(song("news"))

	done := make(chan struct{})
	go func() {
		woken.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("not every watcher woke up")
	}
}
