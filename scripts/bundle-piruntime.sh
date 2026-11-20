#!/bin/sh
# 把本机 pi 的预构建 RPC bundle 拷进 resources/rpc，让打包后的 app 不依赖
# 全局安装的 pi。可重复执行：每次先清空目标目录再整体拷贝。
# 找不到 pi 时只打印提示并正常退出，不阻塞构建。
set -eu

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$HERE/.." && pwd)
DEST="$ROOT/resources/rpc"
NODE=${NODE:-node}

SRC=""
for candidate in \
  "$HOME/.npm-global/lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle" \
  "/opt/homebrew/lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle" \
  "/usr/local/lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle" \
  "$(CDPATH= cd -- "$ROOT/.." 2>/dev/null && pwd)/node_modules/@earendil-works/pi-coding-agent/dist/bundle"; do
  if [ -f "$candidate/rpc-entry.js" ]; then SRC="$candidate"; break; fi
done

if [ -z "$SRC" ] && command -v "$NODE" >/dev/null 2>&1; then
  # 全局布局不一致时，通过 node 从 pi 的真实路径往上找 dist/bundle。
  resolved=$($NODE -e 'const fs=require("fs"),p=require("child_process"),path=require("path");try{const s=fs.realpathSync(p.execFileSync("which",["pi"],{encoding:"utf8"}).trim());let d=path.dirname(s);for(let i=0;i<6;i++){const c=path.join(d,"dist","bundle","rpc-entry.js");if(fs.existsSync(c)){process.stdout.write(path.dirname(c));break}d=path.dirname(d)}}catch(e){}' 2>/dev/null || true)
  [ -n "$resolved" ] && SRC="$resolved"
fi

if [ -z "$SRC" ] || [ ! -f "$SRC/rpc-entry.js" ]; then
  echo "bundle-piruntime: 未找到本机 pi 的 dist/bundle/rpc-entry.js，跳过内置运行时打包。" >&2
  echo "bundle-piruntime: 需要时先执行 npm install -g @earendil-works/pi-coding-agent 再重试。" >&2
  exit 0
fi

rm -rf "$DEST"
mkdir -p "$DEST"
cp -R "$SRC/." "$DEST/"
chmod +x "$DEST/rpc-entry.js" 2>/dev/null || true

# bundle 是 ESM 但没有 package.json，Node 每次启动都会按模块重新解析并在
# 上层目录逐级找 package.json（MODULE_TYPELESS_PACKAGE_JSON）。显式声明类型
# 既消掉告警，也省掉这次多余的解析。
printf '{"type":"module"}\n' > "$DEST/package.json"

# pi 通过 jiti 加载 TypeScript 扩展；bundle 运行时会在 <bundle>/chunks 附近
# 找它，缺失时所有扩展都会加载失败。
JITI=""
for candidate in \
  "$SRC/../../node_modules/jiti" \
  "$HOME/.npm-global/lib/node_modules/@earendil-works/pi-coding-agent/node_modules/jiti"; do
  if [ -d "$candidate" ]; then JITI="$candidate"; break; fi
done
if [ -n "$JITI" ]; then
  mkdir -p "$DEST/node_modules"
  cp -R "$JITI" "$DEST/node_modules/jiti"
  echo "bundle-piruntime: jiti $(du -sh "$DEST/node_modules/jiti" | cut -f1)"
else
  echo "bundle-piruntime: 警告：未找到 jiti，TypeScript 扩展将无法加载" >&2
fi

echo "bundle-piruntime: $(du -sh "$DEST" | cut -f1) 已从 $SRC 拷贝到 $DEST"
