#!/bin/sh
# Copy the built AppLoad bundle to a reMarkable over SSH and (re)start it.
#
#   scripts/deploy.sh [user@host]     default root@10.11.99.1 (USB)
#
# The tablet must already run XOVI + AppLoad (see README). The script detects
# the tablet's architecture, uploads the matching bundle from dist/, keeps the
# app's settings and cache, and restarts a running backend so the new build
# is used the next time the app is opened from AppLoad.
set -eu
TABLET=${1:-root@10.11.99.1}
ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
APP_ROOT=/home/root/xovi/exthome/appload
APP_DEST=$APP_ROOT/tesserae-remarkable

arch=$(ssh "$TABLET" uname -m)
case "$arch" in
  aarch64) bundle=tesserae-remarkable-app ;;
  armv7l|armv6l) bundle=tesserae-remarkable-app-arm32 ;;
  *) echo "Unsupported tablet architecture: $arch" >&2; exit 1 ;;
esac
[ -x "$ROOT/dist/$bundle/backend/entry" ] || { echo "Run 'make build' first; $ROOT/dist/$bundle is missing" >&2; exit 1; }
# shellcheck disable=SC2029  # remote paths are fixed strings, expanded here on purpose
ssh "$TABLET" "[ -d $APP_ROOT ]" || { echo "AppLoad is not installed on the tablet ($APP_ROOT missing). See the README." >&2; exit 1; }

echo "Uploading $bundle to $TABLET:$APP_DEST"
# shellcheck disable=SC2029
ssh "$TABLET" "rm -rf $APP_DEST.new && mkdir -p $APP_DEST.new"
# shellcheck disable=SC2029
tar -C "$ROOT/dist/$bundle" -cf - . | ssh "$TABLET" "tar -C $APP_DEST.new -xf -"
# shellcheck disable=SC2029
ssh "$TABLET" "
  set -e
  chmod 0755 $APP_DEST.new/backend/entry $APP_DEST.new/scripts/brightness_guard.sh
  $APP_DEST.new/backend/entry --self-check $APP_DEST.new
  for p in /proc/[0-9]*; do
    exe=\$(readlink -f \$p/exe 2>/dev/null || true)
    [ \"\$exe\" = \"$APP_DEST/backend/entry\" ] && kill -TERM \${p##*/} 2>/dev/null || true
  done
  rm -rf $APP_DEST.old
  [ -d $APP_DEST ] && mv $APP_DEST $APP_DEST.old || true
  mv $APP_DEST.new $APP_DEST
  rm -rf $APP_DEST.old
  echo 'Installed. On the tablet, open AppLoad and tap Tesserae.'
  echo 'If the app was open before and its screens changed, reboot the tablet first: xochitl caches the loaded QML.'
"
