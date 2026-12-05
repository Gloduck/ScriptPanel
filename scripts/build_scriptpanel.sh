#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'HELP'
Usage: build_scriptpanel.sh [--target OS-ARCH] [--component cli|gui|all] [--output-dir DIR]

Build ScriptPanel executables for Linux, Windows or macOS.
  --target OS-ARCH    linux, windows or macos (e.g. windows-arm64 or macos-amd64).
                      Default: current Go target. Common architectures: amd64, arm64.
  --component NAME    Build cli, gui, or all (default: all).
  --output-dir DIR    Write executables directly to DIR (default: dist/OS-ARCH).
  -h, --help          Show this help.

GUI availability depends on Fyne, a C/C++ toolchain and target graphics libraries.
Set CC and CXX for cross builds. For Windows, prefixed LLVM-MinGW and MinGW-w64
compilers on PATH are detected automatically.
HELP
}

# Fyne v2.6.3 为 ARM64 默认选择 GLES。Windows 桌面的 GLFW 上下文和画笔必须同时使用 GL 2.1。
prepare_windows_arm64_fyne() {
  local module=fyne.io/fyne/v2 version source_dir prefix stem
  export GOWORK=off
  version=$(go list -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$module")
  if [[ $version != v2.6.3 ]]; then
    echo "Expected Fyne v2.6.3 without a replacement in go.mod. Review the Windows ARM64 GUI build for this version." >&2
    exit 1
  fi
  go mod download "$module"
  source_dir=$(go list -m -f '{{.Dir}}' "$module")
  cp -R -- "$source_dir" "$stage/fyne"
  chmod -R u+w "$stage/fyne"
  for prefix in internal/driver/glfw/glfw internal/painter/gl/gl; do
    stem="$stage/fyne/$prefix"
    tail -n +2 "${stem}_core.go" > "${stem}_windows_arm64.go"
    mv -- "${stem}_es.go" "${stem}_es.go.disabled"
  done

  # 相对替换保留共享模块缓存，也避免将随机目录名写入二进制的模块信息。
  go -C "$stage" work init "$project"
  GOWORK="$stage/go.work"
  if command -v cygpath >/dev/null; then
    GOWORK=$(cygpath -am "$GOWORK")
  fi
  go work edit "-replace=$module@$version=./fyne"
}

project=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
target=
component=all
output=
while (( $# )); do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --target|--component|--output-dir)
      if [[ $# -lt 2 || -z $2 || $2 == --* ]]; then
        echo "Missing value for $1." >&2
        exit 2
      fi
      case "$1" in
        --target) target=$2 ;;
        --component) component=$2 ;;
        --output-dir) output=$2 ;;
      esac
      shift 2 ;;
    *) echo "Unknown option: $1. Run with --help for usage." >&2; exit 2 ;;
  esac
done
if [[ -z $target ]]; then
  target="$(go -C "$project" env GOOS)-$(go -C "$project" env GOARCH)"
  target=${target/#darwin-/macos-}
fi
GOOS=${target%-*}
GOARCH=${target##*-}
case "$GOOS" in
  linux|windows) ;;
  macos) GOOS=darwin ;;
  *) echo "Unsupported target: $target. Run with --help for supported targets." >&2; exit 2 ;;
esac
if ! go -C "$project" tool dist list | grep -Fx "$GOOS/$GOARCH" >/dev/null; then
  echo "Unsupported Go target: $target." >&2
  exit 2
fi
case "$component" in
  cli|gui|all) ;;
  *) echo "Unsupported component: $component. Use cli, gui, or all." >&2; exit 2 ;;
esac

output=${output:-"$project/dist/$target"}
mkdir -p -- "$output"
output=$(cd -- "$output" && pwd)
# 同一目标的各组件都编译成功后，再将可执行文件移到输出目录。
stage=$(mktemp -d "$output/.scriptpanel-build.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT
cd -- "$project"
export GOOS GOARCH
suffix=
if [[ $GOOS == windows ]]; then suffix=.exe; fi
if [[ $component != gui ]]; then
  CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$stage/scriptpanel$suffix" ./cmd/scriptpanel
fi
if [[ $component != cli ]]; then
  gui_flags='-s -w'
  gui_args=(-trimpath)
  if [[ $GOOS == windows ]]; then gui_flags+=' -H=windowsgui'; fi
  if [[ $target == windows-amd64 || $target == windows-arm64 ]]; then
    triple=x86_64-w64-mingw32
    if [[ $GOARCH == arm64 ]]; then triple=aarch64-w64-mingw32; fi
    for pair in clang:clang++ gcc:g++; do
      cc="$triple-${pair%:*}"
      cxx="$triple-${pair#*:}"
      if command -v "$cc" >/dev/null && command -v "$cxx" >/dev/null; then
        if [[ -z ${CC:-} && -z $(go env -changed CC) ]]; then export CC="$cc"; fi
        if [[ -z ${CXX:-} && -z $(go env -changed CXX) ]]; then export CXX="$cxx"; fi
        break
      fi
    done
  fi
  if [[ $target == windows-arm64 ]]; then
    prepare_windows_arm64_fyne
    gui_args+=(-tags '')
  fi
  CGO_ENABLED=1 go build "${gui_args[@]}" -ldflags="$gui_flags" -o "$stage/scriptpanel-gui$suffix" ./cmd/scriptpanel-gui
fi
mv -f -- "$stage"/scriptpanel* "$output/"
