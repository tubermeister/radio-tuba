#!/usr/bin/env bash
# Deploys barry.tube, radio included, to the VPS. Run it from anywhere:
#
#	deploy/deploy.sh
#
# Step by step: test everything here, check the VPS has what the radio needs,
# upload the code and the music, build on the VPS, restart, and check the
# site is back. It stops at the first problem, and nothing is restarted until
# every step before has worked, so a failed deploy leaves the old version
# running.

# -e: stop at the first command that fails. -u: using a variable that was
# never set is an error, not an empty string. -o pipefail: a pipeline fails
# when any command in it does, not only the last.
set -euo pipefail

# Work from the blog's folder, wherever the script was started from. The
# upload copies "./" with --delete, so started from anywhere else, it would
# replace the site with whatever folder you happened to be in.
cd "$(dirname "$0")/.."

# deploy/.env holds VPS_HOST and VPS_USER. Like every .env it's gitignored:
# it stays on this machine.
source deploy/.env
: "${VPS_HOST:?deploy/.env has to set VPS_HOST}"
: "${VPS_USER:?deploy/.env has to set VPS_USER}"

REMOTE_DIR="/home/barryblog/barry-blog"
SITE="https://barry.tube"

# remote runs the script it's given on standard input on the VPS, with bash,
# passing REMOTE_DIR as $1. Give it a quoted heredoc (<<'EOF'): then nothing
# in the script is expanded here first, so $RADIO_DATA means the VPS's.
remote() {
  ssh "${VPS_USER}@${VPS_HOST}" bash -s -- "$REMOTE_DIR"
}

# 1. Test everything here first, including that every post loads. The server
# refuses to start with a broken post, and by then the old version has
# already been stopped.
echo "Running the tests..."
go test ./...

# 2. The music goes up with the code (step 4), and --delete makes the VPS's
# copy match yours. So if your track list went missing, the VPS's would be
# deleted too, and the radio, and with it the site, wouldn't start.
if [ ! -s radio-data/originals/tracks.json ]; then
  echo "radio-data/originals/tracks.json is missing or empty. Not deploying: it would delete the VPS's too." >&2
  exit 1
fi

# 3. The site won't start if the radio can't, and the radio needs ffmpeg (it
# encodes every song with it) and RADIO_DATA (where the music is) in the
# VPS's .env. Checked before anything is uploaded.
echo "Checking the VPS has what the radio needs..."
remote <<'EOF'
set -euo pipefail
cd "$1"
problems=0
if ! command -v ffmpeg >/dev/null; then
  echo "ffmpeg isn't installed on the VPS. Install it once (on Debian or Ubuntu: sudo apt install ffmpeg), then deploy again." >&2
  problems=1
fi
# Read RADIO_DATA from .env without running the file as a script. An
# "export " before it, and quotes round the value, are dropped.
radio_data=$(sed -n -E 's/^(export[[:space:]]+)?RADIO_DATA=//p' .env 2>/dev/null | tail -n 1 | tr -d "\"'" || true)
if [ -z "$radio_data" ]; then
  echo "RADIO_DATA isn't set in $1/.env. Add this line to it, then deploy again:" >&2
  echo "  RADIO_DATA=radio-data/originals" >&2
  problems=1
fi
exit "$problems"
EOF

# 4. Upload everything in the blog's folder except what belongs only here:
# Git's history, the local build, the .env files (the VPS has its own) and the
# benchmark results. That includes radio-data, the music: the VPS's copy is
# kept the same as yours, so what plays there is exactly what you've checked.
# Files on the VPS that aren't here are deleted, except excluded ones, so its
# .env and its build survive.
echo "Uploading to ${VPS_USER}@${VPS_HOST}:${REMOTE_DIR}..."
rsync -avz --delete \
  --exclude='.git/' \
  --exclude='out' \
  --exclude='.env' \
  --exclude='bench-results/' \
  ./ "${VPS_USER}@${VPS_HOST}:${REMOTE_DIR}/"

# 5. Build on the VPS and restart. The track list is checked first: if
# RADIO_DATA doesn't lead to one, the radio wouldn't start. A failed build
# stops here too, with the old version still running.
echo "Building and restarting on the VPS..."
remote <<'EOF'
set -euo pipefail
cd "$1"
# The same as in step 3: this is a new connection, so read it again.
radio_data=$(sed -n -E 's/^(export[[:space:]]+)?RADIO_DATA=//p' .env 2>/dev/null | tail -n 1 | tr -d "\"'" || true)
if [ ! -s "$radio_data/tracks.json" ]; then
  echo "There's no track list at $radio_data/tracks.json on the VPS, so the radio wouldn't start. Not restarting: the old version is still running." >&2
  exit 1
fi
/usr/local/go/bin/go build -o out ./cmd
sudo systemctl restart barry-blog.service
# The radio's checks run as the server starts. Give it a moment to start, or
# to fail.
sleep 3
if ! systemctl is-active --quiet barry-blog.service; then
  echo "barry-blog.service didn't stay up after the restart:" >&2
  systemctl status barry-blog.service --no-pager --lines=20 >&2 || true
  exit 1
fi
EOF

# 6. Finally, ask for the home page from here, the way a visitor would.
echo "Checking ${SITE} answers..."
if ! curl --fail --silent --show-error --max-time 15 --output /dev/null "${SITE}/"; then
  echo "${SITE} isn't answering. On the VPS, see why with: sudo journalctl -u barry-blog.service -n 50" >&2
  exit 1
fi

echo "Deploy complete."
