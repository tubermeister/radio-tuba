package main

import (
	"errors"
	"radio-tuba/internal/radio"
	"strconv"
)

var dir = "web/content/posts/"
var domains = []string{"barry.tube", "www.barry.tube"}

// config is every setting the server needs, filled in and checked by
// loadConfig before anything starts.
type config struct {
	platform     string   // PLATFORM: "DEV" or "PROD"
	domains      []string // the names the site answers to; the first is the main one
	radioData    string   // RADIO_DATA: the folder holding tracks.json
	maxListeners int      // RADIO_MAX_LISTENERS, or radio.DefaultMaxListeners if unset
	acmeEmail    string   // EMAIL_ADDRESS used for certs
}

// loadConfig reads the settings through getenv and checks them all,
// returning one error that lists every problem.
func loadConfig(getenv func(string) string) (config, error) {

	radioData := getenv("RADIO_DATA")
	if radioData == "" {
		return config{}, errors.New("RADIO_DATA must be set, it names the folder holding tracks.json and the WAVs")
	}

	maxListeners := radio.DefaultMaxListeners
	if s := getenv("RADIO_MAX_LISTENERS"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return config{}, errors.New("max listeners must be set to a number greater than zero")
		}
		maxListeners = n
	}

	emailAddress := getenv("EMAIL_ADDRESS")

	config := config{
		platform:     getenv("PLATFORM"),
		domains:      domains,
		radioData:    radioData,
		maxListeners: maxListeners,
		acmeEmail:    emailAddress,
	}

	return config, nil
}
