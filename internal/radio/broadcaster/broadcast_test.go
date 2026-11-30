package broadcaster

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// start runs a broadcaster for one test, and makes sure its Run has stopped
// by the time the test ends. The returned function stops it early.
//
// Stopping Run closes every mailbox, so tests only call leave when leaving
// is what they're testing. A deferred leave would also run before this
// cleanup, and if a bug had Run stuck, leave would wait for it forever.
func start(t *testing.T, bufferSize, historySize int) (*AudioBroadcaster, context.CancelFunc) {
	t.Helper()
	b := New(bufferSize, historySize)
	ctx, cancel := context.WithCancel(context.Background())
	go b.Run(ctx)
	t.Cleanup(func() {
		cancel()
		<-b.done
	})
	return b, cancel
}

// recv takes one chunk from ch. If nothing arrives, it fails the test after
// a second instead of hanging. ok is false if ch was closed.
func recv(t *testing.T, ch <-chan []byte) (chunk []byte, ok bool) {
	t.Helper()
	select {
	case chunk, ok = <-ch:
		return chunk, ok
	case <-time.After(time.Second):
		t.Fatal("nothing arrived within a second")
		return nil, false
	}
}

// within fails the test if f hasn't returned after a second.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	finished := make(chan struct{})
	go func() {
		f()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatalf("%s hung", what)
	}
}

func TestEveryListenerGetsEveryChunk(t *testing.T) {
	b, _ := start(t, 8, 0)
	first, _ := b.Subscribe()
	second, _ := b.Subscribe()

	chunks := []string{"one", "two", "three"}
	for _, s := range chunks {
		b.Publish([]byte(s))
	}
	for _, listener := range []<-chan []byte{first, second} {
		for _, want := range chunks {
			if got, ok := recv(t, listener); !ok || string(got) != want {
				t.Fatalf("got %q, %v; want %q, true", got, ok, want)
			}
		}
	}
}

// A listener who stops reading is dropped once their mailbox is full, and
// everyone else carries on as if nothing happened.
func TestSlowListenerIsDropped(t *testing.T) {
	b, _ := start(t, 2, 0)
	slow, leaveSlow := b.Subscribe() // doesn't read until the end
	fast, _ := b.Subscribe()

	for _, s := range []string{"one", "two", "three"} {
		b.Publish([]byte(s))
		if got, ok := recv(t, fast); !ok || string(got) != s {
			t.Fatalf("fast listener got %q, %v; want %q, true", got, ok, s)
		}
	}

	// slow's mailbox held two chunks, so the third got them dropped. The
	// chunks still waiting are thrown away, so the first thing they find is
	// their mailbox closed. Their handler stops at once, instead of first
	// sending a full mailbox at the slow listener's pace.
	if got, ok := recv(t, slow); ok {
		t.Fatalf("slow listener got %q after falling behind; want their mailbox closed and empty", got)
	}

	// Their handler doesn't know they were dropped, and will still call
	// leave. That mustn't close the mailbox a second time, which panics.
	within(t, "leaving after being dropped", leaveSlow)
}

func TestLeaveClosesMailbox(t *testing.T) {
	b, _ := start(t, 8, 0)
	ch, leave := b.Subscribe()

	within(t, "leave", leave)
	if got, ok := recv(t, ch); ok {
		t.Fatalf("got %q after leaving; want the mailbox closed", got)
	}
	within(t, "leaving twice", leave)
	within(t, "Publish with nobody listening", func() { b.Publish([]byte("x")) })
}

func TestStopClosesEveryMailbox(t *testing.T) {
	b, stop := start(t, 8, 0)
	first, _ := b.Subscribe()
	second, _ := b.Subscribe()

	stop()
	for _, ch := range []<-chan []byte{first, second} {
		if got, ok := recv(t, ch); ok {
			t.Fatalf("got %q after Run stopped; want the mailbox closed", got)
		}
	}
}

// Once Run has stopped, nothing receives on its channels any more. Every
// method has to notice (through done) instead of waiting forever.
func TestNothingHangsAfterStop(t *testing.T) {
	tests := []struct {
		name string
		// do returns a description of what went wrong, or "" if nothing did.
		do func(b *AudioBroadcaster, leave func()) (problem string)
	}{
		{"Publish", func(b *AudioBroadcaster, _ func()) string {
			b.Publish([]byte("x"))
			return ""
		}},
		{"Subscribe", func(b *AudioBroadcaster, _ func()) string {
			ch, leave := b.Subscribe()
			defer leave()
			if _, ok := <-ch; ok {
				return "Subscribe gave an open mailbox, but nothing will ever arrive"
			}
			return ""
		}},
		{"leave", func(_ *AudioBroadcaster, leave func()) string {
			leave()
			return ""
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, stop := start(t, 8, 0)
			_, leave := b.Subscribe() // joined while Run was still going
			stop()
			<-b.done // wait until Run has really returned

			var problem string
			within(t, tt.name, func() { problem = tt.do(b, leave) })
			if problem != "" {
				t.Error(problem)
			}
		})
	}
}

// A new listener starts with the last historySize chunks, then carries on
// live. Four chunks are published before they join, so each history size
// shows a different slice of them, including "more history than there
// has been audio".
func TestNewListenerGetsHistory(t *testing.T) {
	before := []string{"one", "two", "three", "four"}
	tests := []struct {
		historySize int
		wantBurst   []string
	}{
		{0, nil},
		{1, []string{"four"}},
		{3, []string{"two", "three", "four"}},
		{5, []string{"one", "two", "three", "four"}}, // only 4 so far
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("history %d", tt.historySize), func(t *testing.T) {
			b, _ := start(t, 8, tt.historySize)
			for _, s := range before {
				b.Publish([]byte(s))
			}

			// Run added each chunk to its history before it could take
			// this subscription, so the burst includes all four.
			ch, _ := b.Subscribe()
			b.Publish([]byte("live"))

			for _, want := range append(tt.wantBurst, "live") {
				if got, ok := recv(t, ch); !ok || string(got) != want {
					t.Fatalf("got %q, %v; want %q, true", got, ok, want)
				}
			}
		})
	}
}

func TestNewRejectsBadSizes(t *testing.T) {
	tests := []struct {
		bufferSize, historySize int
		wantPanic               bool
	}{
		{8, 0, false},
		{8, 7, false},
		{0, 0, true},  // no buffer: everyone would be dropped
		{8, 8, true},  // the burst would fill the mailbox
		{8, 9, true},  // the burst would block Run
		{8, -1, true}, // nonsense
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("New(%d, %d)", tt.bufferSize, tt.historySize), func(t *testing.T) {
			defer func() {
				if panicked := recover() != nil; panicked != tt.wantPanic {
					t.Errorf("panicked = %v, want %v", panicked, tt.wantPanic)
				}
			}()
			New(tt.bufferSize, tt.historySize)
		})
	}
}
