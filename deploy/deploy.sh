#!/usr/bin/env bash
# deploys barry.tube, radio included: test here, upload, build on the VPS, restart, check the site
# stops at the first failure, and the old version keeps running until the restart
set -euo pipefail

# the repo's root, wherever this is started from, as the upload mirrors this folder
cd "$(dirname "$0")/.."

# VPS_HOST (the VPS's Tailscale address) and VPS_USER (barryblog), kept out of git
source deploy/.env
VPS="$VPS_USER@$VPS_HOST"

echo "Testing..."
go test -race ./...

# the upload makes the VPS's music match this folder's, so a missing track list here would delete the VPS's
if [ ! -s radio-data/originals/tracks.json ]; then
  echo "radio-data/originals/tracks.json is missing or empty: not deploying" >&2
  exit 1
fi

echo "Uploading..."
# --delete removes whatever the VPS has that this folder doesn't, apart from the excluded files,
# so the VPS's own .env and build survive
rsync -az --delete \
  --exclude='.git/' \
  --exclude='.env' \
  --exclude='out' \
  --exclude='/cmd/voice/' \
  --exclude='bench-results/' \
  --exclude='.vscode/' \
  --exclude='.DS_Store' \
  ./ "$VPS:barry-blog/"

echo "Building and restarting..."
# runs on the VPS, in barryblog's home, where ssh starts
ssh "$VPS" bash -s <<'EOF'
set -euo pipefail
cd barry-blog
/usr/local/go/bin/go build -o out ./cmd/barry-blog
# spelt exactly as in the sudoers rule, the one command barryblog may run as root
sudo -n systemctl restart barry-blog.service
# restart returns once the program has started, not once it's working
sleep 3
systemctl is-active --quiet barry-blog.service || { systemctl status barry-blog.service --no-pager; exit 1; }
EOF

echo "Checking https://barry.tube..."
curl -fsS -o /dev/null --max-time 15 --retry 3 --retry-all-errors https://barry.tube/
echo "Deploy complete."
