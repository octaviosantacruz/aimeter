#!/bin/sh
# Arma dist/AIMeter.app con:
#   Contents/MacOS/AIMeter    (binario SwiftUI de SwiftPM, release)
#   Contents/MacOS/aimeterd   (daemon Go)
#   Contents/Info.plist       (LSUIElement=true, sin App Sandbox)
# y firma ad-hoc ambos binarios + el bundle.
set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
MACOS_DIR=$(cd "$SCRIPT_DIR/.." && pwd)
ROOT=$(cd "$MACOS_DIR/.." && pwd)

APP_NAME="AIMeter"
APP="$ROOT/dist/$APP_NAME.app"
SWIFT_BIN="$MACOS_DIR/.build/release/$APP_NAME"
DAEMON_BIN="$ROOT/daemon/bin/aimeterd"
INFO_PLIST="$MACOS_DIR/Resources/Info.plist"

if [ ! -x "$SWIFT_BIN" ]; then
  echo "error: falta $SWIFT_BIN (corré: cd macos && swift build -c release)" >&2
  exit 1
fi
if [ ! -x "$DAEMON_BIN" ]; then
  echo "error: falta $DAEMON_BIN (corré: make daemon)" >&2
  exit 1
fi
if [ ! -f "$INFO_PLIST" ]; then
  echo "error: falta $INFO_PLIST" >&2
  exit 1
fi

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$SWIFT_BIN" "$APP/Contents/MacOS/$APP_NAME"
cp "$DAEMON_BIN" "$APP/Contents/MacOS/aimeterd"
cp "$INFO_PLIST" "$APP/Contents/Info.plist"
printf 'APPL????' > "$APP/Contents/PkgInfo"
chmod 755 "$APP/Contents/MacOS/$APP_NAME" "$APP/Contents/MacOS/aimeterd"

# Firma ad-hoc: primero el ejecutable embebido, después el bundle que lo sella.
codesign --force --sign - "$APP/Contents/MacOS/aimeterd"
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"

echo "Bundle listo: $APP"
