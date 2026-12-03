# radio-tuba

radio-tuba is the code behind barry.tube: a small blog with a radio station built in. Radio Barry plays early twentieth-century records from the Library of Congress's National Jukebox, around the clock, whether anyone is listening or not. Every page of the blog has the player in its footer, and moving between pages doesn't interrupt the music.

Everything runs as one Go program, `cmd/barry-blog`. When it starts, it reads its settings from the environment and from a `.env` file if there is one. It starts the radio, builds the website around it, and starts answering visitors. Ctrl+C, or systemd's stop signal, shuts it all down cleanly.

## The radio

The music lives outside the repository, in the folder named by `RADIO_DATA`. A `tracks.json` there lists each recording's WAV file, title, performer, year and source, and can name a photo of the record's label. A song whose file is missing is left out with a warning, rather than stopping the station.

A queue hands out the songs in a shuffled order: every song once a round, and never the same song twice in a row. Playout, the station's clock, has ffmpeg encode each song into the station's format, 128 kbps mono MP3 at a common loudness. It encodes one song ahead, so the next is ready when the current one ends, and plays silence whenever nothing is. It then releases the MP3 in 4 KB chunks at exactly the speed it plays, which is what makes the station live.

The broadcaster copies each chunk to every listener. A new listener starts with the last few seconds, so their player can begin at once. A listener who falls about sixteen seconds behind is dropped, so one slow connection never holds up anyone else. At each new song, playout also updates a now-playing board, which the page follows through Server-Sent Events.

The host can go on air too. Voice notes go to a second, private server that only listens on the machine itself, at `127.0.0.1:8081`. A WAV of up to about ten seconds is checked, encoded and played after the current song. Only one note can wait at a time.

## The website

Posts are Markdown files in `web/content/posts`. Each starts with a little JSON between two `---` lines, giving its title, its date and, optionally, whether it's pinned. The file's name is the post's address. At startup every post is converted to HTML, cleaned of anything unsafe and kept in memory, along with the parsed templates and the RSS feed. Answering a request is then just a lookup and a template. A post that won't load stops the program starting, so a test loads every real post before each deploy.

The home page lists posts five at a time, pinned ones first, then newest first. Each post has its own page, and `/feed.xml` is the feed. The radio's stream, now playing and label photos sit under `/radio/`. The pages use htmx: a link fetches the next page in the background and swaps in only its main content, so the footer, and the player in it, stays put. Without JavaScript, links work as ordinary links.

Every response carries security headers, including a content security policy that only allows the site's own files. Each visitor has limits of their own, on how often they can make requests and on how many radio connections they can hold open. The station as a whole takes at most `RADIO_MAX_LISTENERS` listeners, a thousand unless it's set.

## Running it

Locally you need Go and ffmpeg. Set `PLATFORM=DEV`, and `RADIO_DATA` to the music folder, then run `go run ./cmd/barry-blog` from the repository's root and open http://localhost:8080. The program finds its templates and posts by paths relative to the folder it starts in, so that has to be the root.

In production `PLATFORM` is `PROD`. systemd opens ports 80 and 443 and hands them to the program, so it never needs permission to open them itself. The program gets its own certificates from Let's Encrypt through certmagic, and `EMAIL_ADDRESS` is the contact it gives them. Port 80 only answers Let's Encrypt's challenges and redirects everything else to HTTPS. `deploy/deploy.sh` runs the tests, uploads the code and the music to the VPS, builds there, restarts the service, and checks that the site answers. Setting up a new VPS for it is a one-time job, written out in `deploy/SETUP.md`.
