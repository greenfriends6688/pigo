#!/usr/bin/env bash
# 校验 + 打包本机平台的安装包。
#
#   bash scripts/build.sh                完整校验后构建（macOS 出 .app + .dmg）
#   bash scripts/build.sh --skip-check   跳过校验，直接构建
#   TARGET=darwin/universal bash scripts/build.sh
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"
export PATH="/opt/homebrew/bin:$PATH"

case "${1:-}" in
"" | --skip-check) ;;
*)
    echo "用法: $0 [--skip-check]" >&2
    exit 2
    ;;
esac

if [[ "${1:-}" != "--skip-check" ]]; then
    echo "==> 校验"
    bash scripts/check.sh
fi

# 内置 pi 运行时要先落进 resources/，否则 mygo 打包时不会带上它。
echo "==> 打包内置 pi 运行时"
bash scripts/bundle-piruntime.sh

echo "==> 构建"
if [[ -n "${TARGET:-}" ]]; then
    go tool mygo build -platform "$TARGET"
else
    go tool mygo build
fi

# 声明了 CFBundleLocalizations 之后，系统角色菜单（编辑/窗口等）要按语言落地
# 对应的 .lproj 目录才会真正本地化；空目录即可。
for app in dist/*/Pigo.app; do
    [[ -d "$app" ]] || continue
    mkdir -p "$app/Contents/Resources/zh-Hans.lproj" "$app/Contents/Resources/en.lproj"
done

echo "==> 完成"
ls -la dist 2>/dev/null || true
