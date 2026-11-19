#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC="${SCRIPT_DIR}/output/android-arm64"
ANDROID_APP="${1:-/Users/lijiale/AndroidStudioProjects/SoftwareAcceleration/app}"
ASSET_RUNTIME="${ANDROID_APP}/src/main/assets/ugreenconnect/runtime"
JNI_ARM64="${ANDROID_APP}/src/main/jniLibs/arm64-v8a"

mkdir -p "${ASSET_RUNTIME}" "${JNI_ARM64}"

cp -f "${SRC}/runtime/mqtt-gateway.json" "${ASSET_RUNTIME}/mqtt-gateway.json"
if [[ ! -f "${ASSET_RUNTIME}/config.yaml" ]]; then
  cp -f "${SCRIPT_DIR}/UgreenConnectCore/app/config.yaml" "${ASSET_RUNTIME}/config.yaml"
fi

cp -f "${SRC}/bin/mihomo-host" "${JNI_ARM64}/libugreenconnect_host.so"
cp -f "${SRC}/bin/mihomo" "${JNI_ARM64}/libugreenconnect_core.so"
cp -f "${SRC}/bin/mihomo-mqtt-gateway" "${JNI_ARM64}/libugreenconnect_mqtt.so"
chmod +x "${JNI_ARM64}/"*.so

# Go PIE executables are ET_EXEC; Android only extracts ET_DYN into lib/arm64 at install time.
patch_elf_exec_to_dyn() {
  local target="$1"
  python3 - "$target" <<'PY'
import struct
import sys

path = sys.argv[1]
with open(path, "r+b") as handle:
    handle.seek(16)
    etype = struct.unpack("<H", handle.read(2))[0]
    if etype == 3:
        print(f"already ET_DYN: {path}")
        sys.exit(0)
    if etype != 2:
        raise SystemExit(f"unsupported ELF type {etype} for {path}")
    handle.seek(16)
    handle.write(struct.pack("<H", 3))
print(f"patched ET_EXEC -> ET_DYN: {path}")
PY
}

for so_file in "${JNI_ARM64}/"*.so; do
  patch_elf_exec_to_dyn "${so_file}"
done

echo "Synced runtime config -> ${ASSET_RUNTIME}"
echo "Synced native bins -> ${JNI_ARM64}"
file "${JNI_ARM64}/libugreenconnect_host.so" || true
ls -la "${ASSET_RUNTIME}"
ls -la "${JNI_ARM64}"
