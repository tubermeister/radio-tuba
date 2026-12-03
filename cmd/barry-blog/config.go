package main

import (
	"errors"
	"fmt"
	"radio-tuba/internal/radio"
	"strconv"
)

// just what the server needs.
type config struct {
	platform     string   // PLATFORM: "DEV" or "PROD"
	domains      []string // the names the site answers to
	postsDir     string   // the folder holding the blog's .md posts
	radioData    string   // RADIO_DATA: the folder holding tracks.json
	maxListeners int      // RADIO_MAX_LISTENERS, or radio.DefaultMaxListeners if unset
	acmeEmail    string   // EMAIL_ADDRESS: Let's Encrypt's contact for the certificates, required in PROD
}

// LoadConfig reads the settings through getenv and checks them all,
// returning one error that lists every problem.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		platform:     getenv("PLATFORM"),
		domains:      []string{"barry.tube", "www.barry.tube"},
		postsDir:     "web/content/posts",
		radioData:    getenv("RADIO_DATA"),
		maxListeners: radio.DefaultMaxListeners,
		acmeEmail:    getenv("EMAIL_ADDRESS"),
	}

	var problems []error
	if cfg.platform != "DEV" && cfg.platform != "PROD" {
		problems = append(problems, fmt.Errorf("PLATFORM must be DEV or PROD, not %q", cfg.platform))
	}
	if cfg.radioData == "" {
		problems = append(problems, errors.New("RADIO_DATA must be set: it names the folder holding tracks.json and the WAVs"))
	}
	if s := getenv("RADIO_MAX_LISTENERS"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			problems = append(problems, fmt.Errorf("RADIO_MAX_LISTENERS must be a whole number, 0 or more (0 means no limit), not %q", s))
		} else {
			cfg.maxListeners = n
		}
	}
	if cfg.platform == "PROD" && cfg.acmeEmail == "" {
		problems = append(problems, errors.New("EMAIL_ADDRESS must be set in PROD: it's where Let's Encrypt sends warnings about the certificates"))
	}

	// will return nil if no problems else will list them all as one
	if err := errors.Join(problems...); err != nil {
		return config{}, err
	}
	return cfg, nil
}
