package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// terminal runs the panel as a menu: Enter to record, then a letter to say
// what to do with the recording. q quits, and so does Ctrl-D.
func terminal(p *panel) error {
	// The menu reads typed lines from the terminal, and so does ffmpeg while
	// it records. They take turns, so neither steals the other's keys. That
	// works because a terminal hands over one line per read, so the Scanner
	// never holds on to keys typed after the line it asked for.
	in := bufio.NewScanner(os.Stdin)
	fmt.Printf("Radio Barry voice panel, sending to %s\n", p.url)
	for {
		fmt.Print("\nPress Enter to record, or q and Enter to quit: ")
		if !in.Scan() || strings.TrimSpace(in.Text()) == "q" {
			return in.Err() // nil after q, or at the end of input (Ctrl-D)
		}

		fmt.Printf("Recording, up to %d s. Press q to stop.\n", maxSeconds)
		length, err := p.record()
		if err != nil {
			fmt.Println(err)
			continue
		}
		fmt.Printf("Recorded %.1f s.\n", length.Seconds())

		if !decide(p, in) {
			return in.Err()
		}
	}
}

// decide asks what to do with the recording until it's sent or discarded.
// It returns false if the input ended (Ctrl-D) first.
func decide(p *panel, in *bufio.Scanner) bool {
	for {
		fmt.Print("[p]lay  [s]end  [d]iscard: ")
		if !in.Scan() {
			return false
		}
		switch strings.TrimSpace(in.Text()) {
		case "p":
			if err := p.play(); err != nil {
				fmt.Println("Couldn't play it:", err)
			}
		case "s":
			fmt.Println("Sending…")
			if err := p.send(); err != nil {
				fmt.Println(err) // the recording's still here: try again, or discard it
				continue
			}
			fmt.Println("Queued: it plays after the current song.")
			return true
		case "d":
			if err := p.discard(); err != nil {
				fmt.Println("Couldn't delete it:", err)
			}
			fmt.Println("Discarded.")
			return true
		}
	}
}
