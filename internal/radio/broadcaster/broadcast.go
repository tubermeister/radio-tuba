package broadcaster

import "context"

// AudioBroadcaster copies every chunk it's given to all current listeners.
// Each listener has a channel of their own, and every chunk is put into that that channel

// A new listener's channel starts with the last few chunks (burst on connect) so that their
// player has a few seconds to buffer straight away instead of waiting for them to arrive at
// real-time speed. They will be that much behind live but this doesn't really matter.

// One goroutene, Run owns the set of listeners. Subscribe, leaving and Publish never touch it
// they just send requests to Run over channels and Run handles them one at a time. This
// means that the set needs to mutex, and as only Run can close a channel nothing can be closed
// twice or sent to after closing.

// Chunks are shared not copied, so must make sure to not change slice after publishing.
type AudioBroadcaster struct {
	in          chan []byte      // chunks from playout
	subscribe   chan chan []byte // new listeners' channels. basically send me where you'd like me to put the music
	unsubscribe chan chan []byte // channels of listeners who are leaving
	done        chan struct{}    // closed when Run returns

	bufferSize  int // how many chunks a listener may fall behind before being dropped
	historySize int // how many recent chunks a new listener starts with
}

// New makes an AudioBroadcaster. Each listener may fall up to bufferSize
// chunks behind before being dropped, and starts with the last historySize
// chunks. Call Run to start it.
func New(bufferSize, historySize int) *AudioBroadcaster {
	// with no buffer, a chunk could only be delivered if the listener were
	// waiting at that exact moment, so almost everyone would be dropped
	if bufferSize < 1 {
		panic("broadcaster: bufferSize must be at least 1")
	}
	// Run puts the history in a new channel without checking anything, so
	// we check here if the history can fit in the buffer with room to spare
	// otherwise it would get dropped immediately

	if historySize < 0 || historySize >= bufferSize {
		panic("broadcaster: historySize must be at least 0 and less than bufferSize")
	}
	// the channels have to be made here as a struct's channels start out nil,
	// and sending to or receiving from a nil channel blocks forever
	return &AudioBroadcaster{
		in:          make(chan []byte),
		subscribe:   make(chan chan []byte),
		unsubscribe: make(chan chan []byte),
		done:        make(chan struct{}),
		bufferSize:  bufferSize,
		historySize: historySize,
	}
}

// Run delivers chunks until ctx is cancelled. When it returns, it closes
// every listener's channel, so their handlers know to stop.
func (b *AudioBroadcaster) Run(ctx context.Context) {
	// only Run can see these
	listeners := make(map[chan []byte]struct{})
	var history [][]byte // the last historySize chunks, oldest first

	defer func() {
		for ch := range listeners {
			close(ch)
		}
		// from now on nothing receives on in, subscribe or unsubscribe.
		// closing done tells anyone trying to send there to give up.
		close(b.done)
	}()

	for {
		select {
		// for each chunk we keep a bit of history in case of new listeners
		case chunk := <-b.in:
			if b.historySize > 0 {
				history = append(history, chunk)
				if len(history) > b.historySize {
					// forget the oldest. This only moves the start of the slice
					// append copies the rest to a new array when it runs out of room, so the memory doesn't keep growing
					history = history[1:]
				}
			}

			for ch := range listeners {
				select {
				case ch <- chunk:
				default:
					// have to put a default here, otherwise this would block
					// if can't send a chunk then presumably channel is full, they're too
					// far behind
					// drop 'em and close the channel
					delete(listeners, ch)
					empty(ch) // empty before closing
					close(ch)
				}
			}

		case ch := <-b.subscribe:
			// send a burst on connect
			for _, chunk := range history {
				ch <- chunk
			}
			listeners[ch] = struct{}{}
			// add them to the map

		case ch := <-b.unsubscribe:
			// check if the channel is still there, may be gone already for being slow
			if _, ok := listeners[ch]; ok {
				delete(listeners, ch)
				close(ch)
			}

		case <-ctx.Done():
			return
		}
	}
}

// empty takes whatever is waiting in ch, without waiting for more. Only Run
// ever sends to a channel, so if it waited here for another chunk, it would
// wait forever, and the whole station would stop. Checking len(ch) > 0 and
// then receiving isn't safe either: the listener's handler can take the last
// chunk in between, and the receive would wait.
func empty(ch chan []byte) {
	for {
		select {
		case <-ch:
		default:
			// if there's nothing left can return
			return
		}
	}
}

// Subscribe adds a listener. It returns their channel, which receives every
// chunk published from now on, and a function to call when they leave. The
// channel is closed when they leave, when they fall too far behind, or when
// Run stops. If they fall behind, the chunks still waiting are thrown away,
// so their handler finds the channel closed straight away.
func (b *AudioBroadcaster) Subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, b.bufferSize)

	select {
	case b.subscribe <- ch:
	case <-b.done:
		// presumably Run has stopped so nothing will come so may as
		// well close the channel
		// safe to close here  as run never sees the done channel
		close(ch)
		return ch, func() {}
	}

	leave := func() {
		select {
		case b.unsubscribe <- ch:
		case <-b.done: // run has stopped, and closed ch on its way out
		}
	}
	return ch, leave
}

// Publish gives chunk to every listener. It waits only for Run, never for a
// listener, so a slow listener can't hold up the station. Once Run has
// stopped, chunks are thrown away.
func (b *AudioBroadcaster) Publish(chunk []byte) {
	select {
	case b.in <- chunk:
	case <-b.done:
	}
}
