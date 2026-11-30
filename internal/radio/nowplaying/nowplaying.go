// Package nowplaying keeps track of what's on air, for the web page.
package nowplaying

import (
	"sync"

	"radio-tuba/internal/radio/playout"
)

// Board holds the song on air now, and tells anyone watching when it changes

// This works differently from the audio broadcaster because we don't care
// if a page misses a song change, only the newest song matters. We don't
// need to drop anybody

type Board struct {
	mu      sync.Mutex // playout sets it and http handlers read it so has to be guarded
	current playout.NowPlaying
	changed chan struct{} // closed, then replaced, every time current changes
}

// New makes an empty Board. Until the first Set, Get returns the zero
// NowPlaying.
func New() *Board {
	return &Board{changed: make(chan struct{})}
}

// Set puts a new song on the board. Its signature matches playout's
// Announce, so main can pass board.Set straight to playout.
func (b *Board) Set(np playout.NowPlaying) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current = np
	// Closing a channel wakes every goroutine waiting on it at once, however
	// many there are. A send would wake only one.
	close(b.changed)
	// A closed channel stays closed, so the next change needs a fresh one.
	b.changed = make(chan struct{})
}

// Get returns the song on air, and a channel that will be closed when it
// changes. Wait on the channel, then call Get again for the new song.
func (b *Board) Get() (playout.NowPlaying, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Both read under one lock, so they always match: the channel is the
	// one that closes when *this* song is replaced, never a later one.
	return b.current, b.changed
}
