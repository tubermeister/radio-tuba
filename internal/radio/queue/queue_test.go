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
func newQueue(songs []library.Song, seed uint64) *Queue {
	return New(songs, rand.New(rand.NewPCG(seed, seed)))
}

func TestNextEmpty(t *testing.T) {
	q := newQueue(nil, 1)
	if song, ok := q.Next(); ok {
		t.Errorf("Next on an empty queue = %q, true; want false", song.Title)
	}
}

// With one song, playing it twice in a row can't be avoided, and Next
// mustn't get stuck trying.
func TestNextOneSong(t *testing.T) {
	q := newQueue(testSongs[:1], 1)
	for i := range 3 {
		song, ok := q.Next()
		if !ok || song.Title != testSongs[0].Title {
			t.Fatalf("call %d: Next = %q, %v; want %q, true", i, song.Title, ok, testSongs[0].Title)
		}
	}
}

// Every round plays each song exactly once, and no song plays twice in a
// row, not even where one round ends and the next begins.
func TestNextRounds(t *testing.T) {
	q := newQueue(testSongs, 1)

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

// The same seed must give the same order. That's why New takes the random
// source as a parameter: a test can replay exactly what the station played.
func TestNextRepeatable(t *testing.T) {
	a := newQueue(testSongs, 7)
	b := newQueue(testSongs, 7)
	for i := range 3 * len(testSongs) {
		songA, _ := a.Next()
		songB, _ := b.Next()
		if songA.Title != songB.Title {
			t.Fatalf("call %d: %q from one queue, %q from the other; the same seed should give the same order",
				i, songA.Title, songB.Title)
		}
	}
}

// The very first song must be shuffled too, not always the first one in the
// manifest. If it is shuffled, 20 different seeds all starting with the same
// song has odds of (1/3)^19: about 1 in a billion.
func TestNextFirstSongIsShuffled(t *testing.T) {
	firsts := map[string]int{} // title -> how many seeds started with it
	for seed := range uint64(20) {
		song, _ := newQueue(testSongs, seed).Next()
		firsts[song.Title]++
	}
	if len(firsts) == 1 {
		t.Errorf("all 20 seeds started with the same song %v; the first round isn't being shuffled", firsts)
	}
}
