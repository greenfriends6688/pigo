#!/usr/bin/env bash
# 用固定的本地自签名证书给 dist 下的 Pigo.app 重签。
#
#   bash scripts/sign_local.sh            # 证书不在时自动创建，然后重签
#   IDENTITY="我的证书" bash scripts/sign_local.sh
#
# 为什么需要这一步：mygo 打包出来是 ad-hoc 签名（codesign -dv 里 flags=adhoc），
# 每次重新构建二进制哈希都会变。macOS 的 TCC 对 ad-hoc 应用是按「这份二进制」
# 记授权的，于是重建一次 = 换了一个应用：
#   - 「Pigo.app 想要访问桌面文件夹」每次启动都重新弹；
#   - 手动给的「完全磁盘访问」也跟着失效。
# 换成固定证书签名后，TCC 记的是证书 + bundle id，重建不再让授权作废。
# 设置里的「完全访问」是工具审批模式，和这里的系统隐私授权不是一回事。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

IDENTITY="${PIGO_SIGN_IDENTITY:-Pigo Local Signing}"
KEYCHAIN="${PIGO_SIGN_KEYCHAIN:-$HOME/Library/Keychains/login.keychain-db}"
ENTITLEMENTS="$ROOT_DIR/resources/pigo.entitlements"

# ensure_identity 在钥匙串里没有同名代码签名证书时造一张自签名证书：
# 10 年有效期、codeSigning 用途，私钥导入时把 codesign 设为可信任程序，
# 之后重签不会再弹「security 想访问钥匙串」。
ensure_identity() {
    # 不用 find-identity -v：自签名证书没设系统信任，不会被算作“valid”，
    # 但它照样能签名，而且 TCC 认的正是这张证书的指纹。按证书是否存在判断即可，
    # 否则每次都会再造一张，指定要求一变，授权又白给了。
    if security find-certificate -c "$IDENTITY" "$KEYCHAIN" >/dev/null 2>&1; then
        return 0
    fi
    echo "==> 创建本地代码签名证书：$IDENTITY"
    local tmp
    tmp="$(mktemp -d)"
    trap 'rm -rf "$tmp"' RETURN
    openssl req -x509 -newkey rsa:2048 -sha256 -days 3650 -nodes \
        -keyout "$tmp/key.pem" -out "$tmp/cert.pem" \
        -subj "/CN=$IDENTITY/O=Pigo Local/C=CN" \
        -addext "basicConstraints=critical,CA:false" \
        -addext "keyUsage=critical,digitalSignature" \
        -addext "extendedKeyUsage=critical,codeSigning" >/dev/null 2>&1
    openssl pkcs12 -export -inkey "$tmp/key.pem" -in "$tmp/cert.pem" \
        -out "$tmp/id.p12" -passout pass:pigo -name "$IDENTITY" >/dev/null 2>&1
    security import "$tmp/id.p12" -k "$KEYCHAIN" -P pigo \
        -T /usr/bin/codesign -T /usr/bin/security >/dev/null
    rm -rf "$tmp"
    # 不写系统信任设置：codesign 只用证书与私钥签名，TCC 记的是证书指纹，
    # 两者都不需要把这张自签名证书设成受信任根。
}

ensure_identity

signed=0
for app in dist/*/Pigo.app; do
    [[ -d "$app" ]] || continue
    echo "==> 重签 $app"
    codesign --force --deep --sign "$IDENTITY" \
        --identifier dev.pigo.desktop \
        --entitlements "$ENTITLEMENTS" \
        "$app"
    codesign --verify --verbose=2 "$app" 2>&1 | tail -3 || true
    signed=$((signed + 1))
done

if [[ "$signed" -eq 0 ]]; then
    echo "dist/ 下没有 Pigo.app，先跑 bash scripts/build.sh" >&2
    exit 1
fi

echo "==> 完成。首次重签后系统会再问一次桌面文件夹，允许之后重建不再重复弹窗。"
