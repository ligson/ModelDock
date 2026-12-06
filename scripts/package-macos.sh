#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 4 ]]; then
  echo "用法：scripts/package-macos.sh <version> <arch> <binary-dir> <output-dir>" >&2
  exit 2
fi

VERSION="$1"
ARCH="$2"
BINARY_DIR="$3"
OUTPUT_DIR="$4"
ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
APP_NAME="ModelDock.app"
PACKAGE_NAME="modeldock-desktop-${VERSION}-darwin-${ARCH}"
APP_DIR="$OUTPUT_DIR/$PACKAGE_NAME/$APP_NAME"
ICON_TMP="$(mktemp -d)"
trap 'rm -rf "$ICON_TMP"' EXIT

mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Resources"
cp "$BINARY_DIR/modeldock" "$APP_DIR/Contents/MacOS/modeldock"
cp "$BINARY_DIR/modeldock-desktop" "$APP_DIR/Contents/MacOS/modeldock-desktop"
chmod 755 "$APP_DIR/Contents/MacOS/modeldock" "$APP_DIR/Contents/MacOS/modeldock-desktop"

# Standard macOS drag-and-drop installation target.
ln -s /Applications "$OUTPUT_DIR/$PACKAGE_NAME/Applications"

qlmanage -t -s 1024 -o "$ICON_TMP" "$ROOT_DIR/web/public/modeldock-icon.svg" >/dev/null 2>&1
SOURCE_ICON="$ICON_TMP/modeldock-icon.svg.png"
if [[ ! -f "$SOURCE_ICON" ]]; then
  echo "无法把 ModelDock 图标转换为 macOS 图标。" >&2
  exit 1
fi
ICONSET="$ICON_TMP/ModelDock.iconset"
mkdir -p "$ICONSET"
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" "$SOURCE_ICON" --out "$ICONSET/icon_${size}x${size}.png" >/dev/null
  doubled=$((size * 2))
  sips -z "$doubled" "$doubled" "$SOURCE_ICON" --out "$ICONSET/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$ICONSET" -o "$APP_DIR/Contents/Resources/AppIcon.icns"

cat > "$APP_DIR/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDisplayName</key><string>ModelDock</string>
  <key>CFBundleExecutable</key><string>modeldock-desktop</string>
  <key>CFBundleIdentifier</key><string>com.modeldock.app</string>
  <key>CFBundleIconFile</key><string>AppIcon</string>
  <key>CFBundleIconName</key><string>AppIcon</string>
  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
  <key>CFBundleName</key><string>ModelDock</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>${VERSION#v}</string>
  <key>CFBundleVersion</key><string>${VERSION#v}</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
</dict>
</plist>
EOF

mkdir -p "$OUTPUT_DIR"
hdiutil create -volname "ModelDock ${VERSION#v}" -srcfolder "$OUTPUT_DIR/$PACKAGE_NAME" \
  -ov -format ULFO "$OUTPUT_DIR/$PACKAGE_NAME.dmg" >/dev/null 2>&1
echo "$OUTPUT_DIR/$PACKAGE_NAME.dmg"
