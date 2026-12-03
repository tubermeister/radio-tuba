package queue

import (
	"math/rand/v2"

	"radio-tuba/internal/radio/library"
)

type Queue struct {
	songs []library.Song
	order []int // a shuffled list of indexes into songs
	next  int   // position in order of the song to play next
	last  int   // index of the song that played last, -1 before the first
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
	// start as if a round has just ended, so the first Next shuffles.
	q.next = len(q.order)
	return q
}

// Next returns the song to play now, or false if there are no songs at all.
func (q *Queue) Next() (library.Song, bool) {

	if len(q.songs) == 0 {
		return library.Song{}, false
	}

	// end of a round so shuffle for the next one.
	if q.next == len(q.order) {
		q.rng.Shuffle(len(q.order), func(i, j int) {
			q.order[i], q.order[j] = q.order[j], q.order[i]
		})
		// doesn't really matter here but extra logic to make sure that a fresh
		// shuffle doesn't start with tthe song that just finished

		if len(q.order) > 1 && q.order[0] == q.last {
			end := len(q.order) - 1
			q.order[0], q.order[end] = q.order[end], q.order[0]
		}
		q.next = 0
	}

	// remember this song so the next shuffle can avoid repeating it.
	q.last = q.order[q.next]
	q.next++
	return q.songs[q.last], true
}
