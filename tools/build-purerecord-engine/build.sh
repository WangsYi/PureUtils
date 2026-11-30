#!/usr/bin/env bash
set -euo pipefail

# Reproducible Windows x64 purerecord_engine.dll cross-build script.
# Intended for Ubuntu (ubuntu-latest) with x86_64-w64-mingw32 (-win32 thread model).
# Bundles: WGC/DXGI/GDI screen capture + WASAPI audio + trimmed static FFmpeg 7.1 + x264 + zlib.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HOST="${HOST:-x86_64-w64-mingw32}"
WORK_DIR="${WORK_DIR:-/tmp/purerecord-engine}"
SRC_DIR="$WORK_DIR/src"
BUILD_DIR="$WORK_DIR/build"
PREFIX="$WORK_DIR/prefix"
OUT_DIR="${OUT_DIR:-$PWD/out}"
NPROC="${NPROC:-$(nproc)}"

ZLIB_VER="1.3.1"
FFMPEG_VER="n7.1.1"
X264_BRANCH="stable"

mkdir -p "$SRC_DIR" "$BUILD_DIR" "$PREFIX/lib/pkgconfig" "$PREFIX/include" "$OUT_DIR"

export PKG_CONFIG_LIBDIR="$PREFIX/lib/pkgconfig:$PREFIX/share/pkgconfig"
export PKG_CONFIG_PATH=""
export PKG_CONFIG="pkg-config --static"
export CFLAGS="-Os -ffunction-sections -fdata-sections -DNDEBUG"
export CXXFLAGS="-Os -ffunction-sections -fdata-sections -DNDEBUG"
export LDFLAGS="-L$PREFIX/lib -Wl,--gc-sections -static-libgcc -static-libstdc++"

fetch_tar() {
  local name="$1"
  local url="$2"
  local dest="$SRC_DIR/$name"
  rm -rf "$dest"
  mkdir -p "$dest"
  echo "==> Downloading $name ($url)"
  curl -fsSL --retry 3 --retry-delay 2 "$url" | tar -xz --strip-components=1 -C "$dest"
}

echo "=== [1/4] Building zlib $ZLIB_VER ==="
fetch_tar "zlib" "https://github.com/madler/zlib/archive/refs/tags/v${ZLIB_VER}.tar.gz"
make -C "$SRC_DIR/zlib" -f win32/Makefile.gcc \
  PREFIX="${HOST}-" \
  LOC="-Os -ffunction-sections -fdata-sections -DNDEBUG" \
  -j"$NPROC" libz.a
install -m 644 "$SRC_DIR/zlib/libz.a" "$PREFIX/lib/libz.a"
install -m 644 "$SRC_DIR/zlib/zlib.h" "$SRC_DIR/zlib/zconf.h" "$PREFIX/include/"
cat > "$PREFIX/lib/pkgconfig/zlib.pc" <<EOF
prefix=${PREFIX}
exec_prefix=\${prefix}
libdir=\${exec_prefix}/lib
includedir=\${prefix}/include

Name: zlib
Description: zlib compression library
Version: ${ZLIB_VER}
Libs: -L\${libdir} -lz
Cflags: -I\${includedir}
EOF

echo "=== [2/4] Building static x264 ($X264_BRANCH, win32threads) ==="
rm -rf "$SRC_DIR/x264"
git clone --depth=1 --branch "$X264_BRANCH" https://code.videolan.org/videolan/x264.git "$SRC_DIR/x264"
mkdir -p "$BUILD_DIR/x264"
pushd "$BUILD_DIR/x264" >/dev/null
"$SRC_DIR/x264/configure" \
  --host="$HOST" \
  --cross-prefix="${HOST}-" \
  --prefix="$PREFIX" \
  --enable-static \
  --disable-cli \
  --enable-win32thread \
  --disable-opencl \
  --disable-lavf \
  --disable-ffms \
  --disable-gpac \
  --disable-lsmash \
  --enable-strip \
  --extra-cflags="-Os -ffunction-sections -fdata-sections -DNDEBUG"
make -j"$NPROC"
make install
popd >/dev/null

echo "=== [3/4] Building trimmed static FFmpeg $FFMPEG_VER (encoder + GIF filtergraph) ==="
fetch_tar "ffmpeg" "https://github.com/FFmpeg/FFmpeg/archive/refs/tags/${FFMPEG_VER}.tar.gz"
mkdir -p "$BUILD_DIR/ffmpeg"
pushd "$BUILD_DIR/ffmpeg" >/dev/null
"$SRC_DIR/ffmpeg/configure" \
  --arch=x86_64 \
  --target-os=mingw32 \
  --cross-prefix="${HOST}-" \
  --pkg-config=pkg-config \
  --pkg-config-flags="--static" \
  --prefix="$PREFIX" \
  --enable-static \
  --disable-shared \
  --enable-gpl \
  --enable-version3 \
  --enable-small \
  --disable-all \
  --disable-autodetect \
  --disable-programs \
  --disable-doc \
  --disable-debug \
  --disable-avdevice \
  --disable-network \
  --disable-postproc \
  --disable-pthreads \
  --enable-w32threads \
  --enable-avcodec \
  --enable-avformat \
  --enable-avutil \
  --enable-swscale \
  --enable-swresample \
  --enable-avfilter \
  --enable-zlib \
  --enable-libx264 \
  --enable-mediafoundation \
  --enable-encoder=libx264,h264_mf,aac,gif \
  --enable-decoder=h264,hevc,aac,pcm_s16le,pcm_f32le,gif,rawvideo \
  --enable-muxer=mp4,gif \
  --enable-demuxer=mov,mp4,matroska,gif \
  --enable-parser=h264,aac \
  --enable-bsf=h264_mp4toannexb,aac_adtstoasc \
  --enable-protocol=file \
  --enable-filter=scale,fps,format,palettegen,paletteuse,split,null,anull,aresample,aformat,buffersink,buffer,abuffersink,abuffer \
  --extra-cflags="-I${PREFIX}/include -Os -ffunction-sections -fdata-sections -DNDEBUG" \
  --extra-ldflags="-L${PREFIX}/lib"
make -j"$NPROC"
make install
popd >/dev/null

# Strip stray .dll.a import libs so static archives always win
find "$PREFIX/lib" -name "*.dll.a" -print -delete || true

echo "=== [4/4] Linking purerecord_engine.dll & smoke_test.exe ==="
"${HOST}-g++" -std=c++17 -O2 -Wall -Wextra \
  -ffunction-sections -fdata-sections -DNDEBUG \
  -D__STDC_CONSTANT_MACROS -D__STDC_LIMIT_MACROS \
  -I"$PREFIX/include" -I"$SCRIPT_DIR" \
  -c "$SCRIPT_DIR/purerecord_engine.cpp" -o "$BUILD_DIR/purerecord_engine.o"

"${HOST}-g++" -shared \
  -Wl,--gc-sections -Wl,--exclude-libs,ALL \
  -static -static-libgcc -static-libstdc++ \
  "$BUILD_DIR/purerecord_engine.o" \
  -Wl,--start-group \
  "$PREFIX/lib/libavfilter.a" \
  "$PREFIX/lib/libavformat.a" \
  "$PREFIX/lib/libavcodec.a" \
  "$PREFIX/lib/libswscale.a" \
  "$PREFIX/lib/libswresample.a" \
  "$PREFIX/lib/libavutil.a" \
  "$PREFIX/lib/libx264.a" \
  "$PREFIX/lib/libz.a" \
  -Wl,--end-group \
  -lole32 -loleaut32 -luuid -lgdi32 -luser32 -ladvapi32 -lbcrypt -lmfuuid -lstrmiids -lwinmm -lshlwapi \
  -o "$OUT_DIR/purerecord_engine.dll"

"${HOST}-strip" --strip-unneeded "$OUT_DIR/purerecord_engine.dll"

"${HOST}-gcc" -O2 -Wall -Wextra -Werror -static \
  -I"$SCRIPT_DIR" \
  "$SCRIPT_DIR/smoke_test.c" \
  -o "$OUT_DIR/smoke_test.exe"

echo "=== Verifying PE imports & exports ==="
IMPORTS="$("${HOST}-objdump" -p "$OUT_DIR/purerecord_engine.dll" | awk '/DLL Name:/ {print tolower($3)}' | sort -u)"
echo "$IMPORTS"

while IFS= read -r dll; do
  [[ -z "$dll" ]] && continue
  case "$dll" in
    advapi32.dll|api-ms-win-*.dll|bcrypt.dll|d3d11.dll|dxgi.dll|gdi32.dll|kernel32.dll|mfplat.dll|mfuuid.dll|msvcrt.dll|ntdll.dll|ole32.dll|oleaut32.dll|rpcrt4.dll|secur32.dll|shell32.dll|shlwapi.dll|ucrtbase.dll|user32.dll|winmm.dll|ws2_32.dll)
      ;;
    *)
      echo "ERROR: Non-system DLL dependency detected in purerecord_engine.dll: $dll" >&2
      exit 1
      ;;
  esac
done <<< "$IMPORTS"

EXPORTS="$("${HOST}-objdump" -p "$OUT_DIR/purerecord_engine.dll")"
for sym in \
  pre_api_version \
  pre_capabilities \
  pre_last_error \
  pre_session_create \
  pre_session_start \
  pre_session_pause \
  pre_session_stop \
  pre_session_stats \
  pre_session_destroy \
  pre_probe_media \
  pre_transcode_mp4 \
  pre_transcode_gif \
  pre_encode_test_clip; do
  if ! grep -q "$sym" <<< "$EXPORTS"; then
    echo "ERROR: Missing export symbol $sym in purerecord_engine.dll" >&2
    exit 1
  fi
done

cat > "$OUT_DIR/LICENSES-purerecord-engine.txt" <<'EOF'
PureUtils purerecord_engine.dll Third-Party License Notices
=============================================================

This Windows x64 recording & transcoding engine statically bundles:

1. FFmpeg (https://ffmpeg.org) — n7.1.1 (trimmed encoder/muxer/GIF build)
   Licensed under GPL-2.0-or-later (when built with --enable-gpl and libx264).
   Full source code: https://github.com/FFmpeg/FFmpeg/releases/tag/n7.1.1

2. x264 (https://www.videolan.org/developers/x264.html) — stable branch
   Licensed under GNU General Public License v2 or later (GPL-2.0-or-later).
   Full source code: https://code.videolan.org/videolan/x264

3. zlib (https://zlib.net) — 1.3.1
   Licensed under the zlib License.

Compatible with PureUtils' GNU Affero General Public License v3.0 (AGPL-3.0).
EOF

7z a -t7z -mx=9 "$OUT_DIR/purerecord-engine-x64.7z" \
  "$OUT_DIR/purerecord_engine.dll" \
  "$OUT_DIR/LICENSES-purerecord-engine.txt"

(
  cd "$OUT_DIR"
  sha256sum purerecord-engine-x64.7z purerecord_engine.dll > SHA256SUMS.txt
)

ls -lh "$OUT_DIR"
cat "$OUT_DIR/SHA256SUMS.txt"
