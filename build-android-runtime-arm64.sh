#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT_DIR="${1:-${SCRIPT_DIR}/output/release/android}"
RUNTIME_SOURCE="${2:-Host}"
if [[ "${RUNTIME_SOURCE}" == "Host" ]]; then
  RUNTIME_DIR="${SCRIPT_DIR}/UgreenConnectHost"
elif [[ "${RUNTIME_SOURCE}" == "Stub" ]]; then
  RUNTIME_DIR="${SCRIPT_DIR}/UgreenConnectAndroidRuntime"
else
  echo "unsupported runtime source: ${RUNTIME_SOURCE}" >&2
  exit 1
fi
JNI_ARM64_DIR="${OUT_DIR}/jniLibs/arm64-v8a"
RUNTIME_SO_PATH="${JNI_ARM64_DIR}/libugreenconnect_runtime.so"

log() {
  echo "[android-runtime-arm64] $*"
}

resolve_ndk_root() {
  local candidates=(
    "${ANDROID_NDK_HOME:-}"
    "${ANDROID_NDK_ROOT:-}"
    "${ANDROID_HOME:-}/ndk"
    "${ANDROID_SDK_ROOT:-}/ndk"
    "${HOME:-}/Android/Sdk/ndk"
  )
  for candidate in "${candidates[@]}"; do
    [[ -n "${candidate}" && -d "${candidate}" ]] || continue
    if [[ -d "${candidate}/toolchains/llvm/prebuilt" ]]; then
      echo "${candidate}"
      return
    fi
    local version
    version="$(find "${candidate}" -mindepth 1 -maxdepth 1 -type d | sort -r | head -n 1 || true)"
    if [[ -n "${version}" && -d "${version}/toolchains/llvm/prebuilt" ]]; then
      echo "${version}"
      return
    fi
  done
  echo "Android NDK not found. Set ANDROID_NDK_HOME or ANDROID_NDK_ROOT." >&2
  exit 1
}

host_tag() {
  case "$(uname -s)" in
    Darwin) echo "darwin-x86_64" ;;
    Linux) echo "linux-x86_64" ;;
    *) echo "unsupported" ;;
  esac
}

command -v go >/dev/null 2>&1 || { echo "go not found in PATH" >&2; exit 1; }

NDK_ROOT="$(resolve_ndk_root)"
HOST_TAG="$(host_tag)"
[[ "${HOST_TAG}" != "unsupported" ]] || { echo "unsupported host OS for Android NDK clang" >&2; exit 1; }
CLANG="${NDK_ROOT}/toolchains/llvm/prebuilt/${HOST_TAG}/bin/aarch64-linux-android24-clang"
[[ -x "${CLANG}" ]] || { echo "Android clang not found: ${CLANG}" >&2; exit 1; }

mkdir -p "${JNI_ARM64_DIR}"

log "$(go version || true)"
log "out: ${OUT_DIR}"
log "ndk: ${NDK_ROOT}"
log "runtime source: ${RUNTIME_SOURCE}"

(
  cd "${RUNTIME_DIR}"
  GOOS=android \
  GOARCH=arm64 \
  CGO_ENABLED=1 \
  CC="${CLANG}" \
    go build -buildmode=c-shared -trimpath -ldflags "-s -w -buildid=" -o "${RUNTIME_SO_PATH}" .
)

log "runtime .so ready: ${RUNTIME_SO_PATH}"
