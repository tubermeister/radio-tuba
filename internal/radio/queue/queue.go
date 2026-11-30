package queue

import (
	"math/rand/v2"

	"radio-tuba/internal/radio/library"
)

// Queue hands out songs in a shuffled order: every song once per round, then
// a fresh shuffle. A song never plays twice in a row, even across rounds.

type Queue struct {
	songs []library.Song
	order []int // a shuffled list of indexes into songs
	next  int   // position in order of the song to play next
	last  int   // index of the song that played last; -1 before the first
	rng   *rand.Rand
}

// New makes a queue of songs. rng decides the shuffles: tests pass a fixed
// seed so the order repeats, and main passes a random one.
func New(songs []library.Song, rng *rand.Rand) *Queue {
	q := &Queue{
		songs: songs,
		last:  -1, // no song's index is -1, so the first shuffle never swaps
		rng:   rng,
	}
	q.order = make([]int, len(songs))
	for i := range q.order {
		q.order[i] = i
	}
	// Start as if a round has just ended, so the first Next shuffles.
	q.next = len(q.order)
	return q
}

// Next returns the song to play now, or false if there are no songs at all.
func (q *Queue) Next() (library.Song, bool) {

	if len(q.songs) == 0 {
		return library.Song{}, false
	}

	// End of a round: shuffle for the next one.
	if q.next == len(q.order) {
		q.rng.Shuffle(len(q.order), func(i, j int) {
			q.order[i], q.order[j] = q.order[j], q.order[i]
		})

		// A fresh shuffle can start with the song that just finished. Swap it
		// to the end of the round so it doesn't play twice in a row.
		if len(q.order) > 1 && q.order[0] == q.last {
			last := len(q.order) - 1
			q.order[0], q.order[last] = q.order[last], q.order[0]
		}
		q.next = 0
	}

	// Remember this song, so the next shuffle can avoid repeating it.
	q.last = q.order[q.next]
	q.next++
	return q.songs[q.last], true
}
