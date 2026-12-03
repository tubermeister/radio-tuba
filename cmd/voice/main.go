// Command voice is the Radio Barry voice panel. It records a note of up to
// 10 seconds on this Mac, makes it sound like a 1920s wireless with a
// record's crackle behind it, lets you listen back, and sends it to the
// station, which plays it after the current song.
//
//	go run ./cmd/voice
//	go run ./cmd/voice -url https://your-vps.your-tailnet.ts.net/voice
//
// It needs ffmpeg to record, and afplay, which comes with macOS, to play
// back.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func main() {
	// All the work is in run, so its defers (deleting the recording) still
	// happen when something fails. os.Exit ends the program on the spot,
	// skipping every defer, so it's only called here, once run has returned.
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "voice:", err)
		os.Exit(1)
	}
}

// This is all setup to run on mac, hence afplay so ymmv
func run() error {
	stationURL := flag.String("url", "http://127.0.0.1:8081/voice", "the station's voice endpoint")
	mic := flag.String("mic", "default",
		`the microphone: "default" for the input chosen in System Settings → Sound, `+
			`or a name or number from: ffmpeg -f avfoundation -list_devices true -i ""`)
	flag.Parse()

	// find out now if a tool is missing
	for _, tool := range []string{"ffmpeg", "afplay"} {
		if _, err := exec.LookPath(tool); err != nil {
			return err
		}
	}

	dir, err := os.MkdirTemp("", "voice-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	p := &panel{
		url:    *stationURL,
		mic:    *mic,
		clip:   filepath.Join(dir, "note.wav"),
		aged:   filepath.Join(dir, "aged.wav"),
		client: &http.Client{Timeout: 30 * time.Second},
	}
	return terminal(p)
}
