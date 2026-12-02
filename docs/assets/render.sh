#!/bin/sh
# Renders the SVG sources with headless Chrome, so the images look the same
# everywhere regardless of installed fonts:
#   banner.svg -> banner.png (README banner, 2x)
#   social.svg -> social.png (GitHub social preview, 1280x640, 1x: GitHub's
#                             recommended size, well under its 1 MB limit)
set -eu
cd "$(dirname "$0")"
chrome=${CHROME:-google-chrome}

render() { # src out width height scale
  "$chrome" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor="$5" \
    --default-background-color=00000000 --window-size="$3,$4" \
    --screenshot="$PWD/$2" "file://$PWD/$1" 2>/dev/null
  echo "wrote $PWD/$2"
}

render banner.svg banner.png 1280 400 2
render social.svg social.png 1280 640 1
