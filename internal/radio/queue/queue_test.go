package queue

import (
	"math/rand/v2"
	"slices"
	"testing"

	"radio-tuba/internal/radio/library"
)

// Three songs, not one. With a single song every order is the same order,
// so most shuffling bugs can't show up.
var testSongs = []library.Song{
	{Title: "Where Is My Boy To-Night"},
	{Title: "Stars and Stripes Forever"},
	{Title: "Vesti la giubba"},
}

// newQueue makes a queue whose shuffles come from a fixed seed, so every run
// of a test sees the same "random" order and a failure can be reproduced.
func newQueue(songs []library.Song) *Queue {
	return New(songs, rand.New(rand.NewPCG(1, 1)))
}

func TestNextEmpty(t *testing.T) {
	q := newQueue(nil)
	if song, ok := q.Next(); ok {
		t.Errorf("Next on an empty queue = %q, true; want false", song.Title)
	}
}

// Every round plays each song exactly once, and no song plays twice in a
// row, not even where one round ends and the next begins.
func TestNextRounds(t *testing.T) {
	q := newQueue(testSongs)

	var want []string
	for _, s := range testSongs {
		want = append(want, s.Title)
	}
	slices.Sort(want)

	// A fresh shuffle starts with the song that just played about one time
	// in three, so 100 rounds are sure to exercise the swap that prevents it.
	previous := ""
	for round := range 100 {
		var got []string
		for range len(testSongs) {
			song, ok := q.Next()
			if !ok {
				t.Fatalf("round %d: Next returned false", round)
			}
			if song.Title == previous {
				t.Fatalf("round %d: %q played twice in a row", round, song.Title)
			}
			previous = song.Title
			got = append(got, song.Title)
		}

		// Sorting the round makes the check order-free: whatever the
		// shuffle did, the sorted round must equal the sorted song list.
		if sorted := slices.Sorted(slices.Values(got)); !slices.Equal(sorted, want) {
			t.Fatalf("round %d played %q; want each of %q exactly once", round, got, want)
		}
	}
}
