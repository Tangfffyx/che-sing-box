#!/bin/sh
# che 一键安装 / 升级：判断 CPU、下载并校验 che、打开菜单
#   wget -qO- https://github.com/Tangfffyx/che-sing-box/releases/latest/download/install.sh | sh
set -e

REPO="Tangfffyx/che-sing-box"
BASE="https://github.com/${REPO}/releases/latest/download"
TARGET="/usr/local/bin/che"

say() { printf '  \033[1;38;5;81m•\033[0m %s\n' "$1"; }
ok()  { printf '  \033[1;38;5;78m✓\033[0m %s\n' "$1"; }
die() { printf '  \033[1;38;5;203m✗\033[0m %s\n' "$1" >&2; exit 1; }

[ "$(id -u)" = "0" ] || die "请用 root 账号运行（可先执行 sudo -i）。"

case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "不支持的 CPU 架构：$(uname -m)（仅支持 amd64 / arm64）" ;;
esac

fetch() {
  if command -v wget >/dev/null 2>&1; then
    wget -qO "$2" "$1"
  elif command -v curl >/dev/null 2>&1; then
    curl -fsSL -o "$2" "$1"
  else
    die "系统缺少 wget 和 curl，无法下载。"
  fi
}

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT INT TERM

say "正在下载 che（${ARCH}）..."
fetch "${BASE}/che-linux-${ARCH}" "$TMP/che" || die "下载失败，请检查服务器网络后重试。"
fetch "${BASE}/sha256sum.txt" "$TMP/sha256sum.txt" || die "校验文件下载失败，请稍后重试。"

WANT="$(awk -v f="che-linux-${ARCH}" '$2 == f || $2 == "*" f {print $1; exit}' "$TMP/sha256sum.txt")"
GOT="$(sha256sum "$TMP/che" | awk '{print $1}')"
[ -n "$WANT" ] && [ "$WANT" = "$GOT" ] || die "文件校验不通过，可能已损坏，已取消安装。"

chmod 755 "$TMP/che"
mkdir -p /usr/local/bin
mv -f "$TMP/che" "$TARGET"
ok "che $("$TARGET" version | awk '{print $2}') 已就绪"

# 升级时让后台服务换用新程序（节点不受影响）
if [ -f /etc/systemd/system/che.service ] && command -v systemctl >/dev/null 2>&1; then
  systemctl restart che >/dev/null 2>&1 || true
elif [ -f /etc/init.d/che ] && command -v rc-service >/dev/null 2>&1; then
  rc-service che restart >/dev/null 2>&1 || true
fi

if [ -r /dev/tty ] && [ -w /dev/tty ]; then
  exec "$TARGET" </dev/tty >/dev/tty 2>&1
fi
say "输入 che 打开菜单。"
