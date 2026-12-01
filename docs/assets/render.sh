#!/bin/sh
# Renders banner.svg to banner.png (2x) with headless Chrome, so the README
# banner looks the same everywhere regardless of installed fonts.
set -eu
cd "$(dirname "$0")"
chrome=${CHROME:-google-chrome}
"$chrome" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=2 \
  --default-background-color=00000000 --window-size=1280,400 \
  --screenshot="$PWD/banner.png" "file://$PWD/banner.svg" 2>/dev/null
echo "wrote $PWD/banner.png"
