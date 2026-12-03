// Radio Barry's player, in the footer of every page. It runs once, when the
// first page loads: after that, htmx swaps in each new page's <main> and
// leaves the footer, and this script, alone.

// ---- The player ----
//
// A radio has no pause: the broadcast carries on without you. So the button
// is Listen/Stop, and Stop really hangs up, which frees this listener's place
// on the server at once. A pause would hold the connection open until the
// server gave up on it.
const audio = new Audio(); // never shown: the controls below drive it
const button = document.getElementById('tune');
const statusLine = document.getElementById('radio-status');
const volume = document.getElementById('volume');

// The radio is on exactly when the audio has a source. Asking the audio,
// rather than keeping a variable of our own, means the two can't disagree.
const isOn = () => audio.hasAttribute('src');

function listen() {
  // A new connection every time, so you always join what's on air now.
  audio.src = '/radio/stream';
  button.textContent = 'Stop';
  statusLine.textContent = 'Tuning in…';
  // play() returns a promise, which fails if Stop is pressed before the
  // music starts, or if the stream can't be played. The error event below
  // deals with the second, and the first needs nothing, so catch both
  // instead of letting them show up as uncaught errors.
  audio.play().catch(() => {});
}

// stop hangs up, and shows message (if any) in place of the status.
function stop(message = '') {
  // With no source, load() abandons the download, which closes the
  // connection. Not audio.src = '': an empty URL means this very page, and
  // the browser would try to play the home page's HTML as audio.
  audio.removeAttribute('src');
  audio.load();
  button.textContent = 'Listen';
  statusLine.textContent = message;
}

button.addEventListener('click', () => (isOn() ? stop() : listen()));

audio.addEventListener('playing', () => {
  statusLine.textContent = '';
});
// Playback is waiting for more audio: at the start, or if the connection
// slows down.
audio.addEventListener('waiting', () => {
  statusLine.textContent = 'Tuning in…';
});
// Paused from outside the page: a keyboard's media key, a headset button,
// the browser's or the system's media controls. Treat it as Stop. Two
// pauses are skipped: the one stop() itself causes (the source is already
// gone), and the one just before 'ended', which has a message of its own.
audio.addEventListener('pause', () => {
  if (isOn() && !audio.ended) stop();
});
// The page can't see HTTP status codes, so a full station (503) looks the
// same as a server that's down: the stream just isn't playable.
audio.addEventListener('error', () => {
  stop("Couldn't tune in. Please try again in a minute.");
});
// The server finished the stream: it's restarting after a deploy, say.
audio.addEventListener('ended', () => {
  stop('Off air. Press Listen to tune in again.');
});

// ---- Volume ----
//
// iPhones and iPads leave volume to the device's own buttons: a page can't
// change it, and it always reads back as 1. Hide the slider there rather
// than show one that does nothing.
audio.volume = 0.5;
if (audio.volume !== 0.5) {
  document.getElementById('volume-control').hidden = true;
}
audio.volume = volume.valueAsNumber;
// 'input' fires continuously while the slider moves; 'change' would only
// fire once it's let go.
volume.addEventListener('input', () => {
  audio.volume = volume.valueAsNumber;
});

// ---- Now playing ----
//
// /radio/now-playing is Server-Sent Events: the server pushes a line of JSON
// each time a song starts. EventSource reconnects by itself if the
// connection drops.
const nowPlaying = document.getElementById('now-playing');
const art = document.getElementById('art');
const station = new EventSource('/radio/now-playing');
station.onmessage = (event) => {
  const song = JSON.parse(event.data);
  // textContent, never innerHTML: the browser shows the text as text, so a
  // title containing <script> could never run as code.
  // A note from the host has no year, so there's none to show.
  const year = song.year ? ` (${song.year})` : '';
  nowPlaying.textContent = `${song.title}, ${song.performer}${year}`;
  // The record's label, if there's a photo of it. encodeURIComponent keeps
  // a name with a space or a # in it from breaking the address.
  art.hidden = !song.art;
  if (song.art) {
    art.src = `/radio/art/${encodeURIComponent(song.art)}`;
    art.alt = `The label of the record: ${song.title}, ${song.performer}`;
  }
};
// The connection dropped, so the last song shown may be over. Say so rather
// than leave it up. Once EventSource reconnects, the server's first message
// puts the current song back.
station.onerror = () => {
  nowPlaying.textContent = 'Off air';
  art.hidden = true;
};
