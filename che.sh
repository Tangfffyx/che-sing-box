#!/bin/sh
# che 一键安装 / 升级：判断 CPU、下载并校验 che、打开菜单；国内下载慢时可填 GitHub 加速地址
#   wget -qO- https://github.com/Tangfffyx/che-sing-box/releases/latest/download/che.sh | sh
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

# fetch_wait 地址 文件 秒数：后台下载，实时显示已等待时间；秒数为 0 时不限时，超时返回 2
fetch_wait() {
  fetch "$1" "$2" 2>/dev/null &
  pid=$!
  i=0
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$3" -gt 0 ] && [ "$i" -ge "$3" ]; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
      printf '\r\033[K'
      return 2
    fi
    printf '\r  \033[1;38;5;81m•\033[0m 正在下载 che（%s）... 已等待 %s 秒' "$ARCH" "$i"
    sleep 1
    i=$((i + 1))
  done
  printf '\r\033[K'
  wait "$pid"
}

# 下载加速：大文件走加速地址（加在 GitHub 地址前面），校验值始终直连 GitHub
normalize_mirror() {
  m="$(printf '%s' "$1" | tr -d '[:space:]')"
  case "$m" in
    http://*|https://*) ;;
    *) return 1 ;;
  esac
  case "$m" in */) ;; *) m="$m/" ;; esac
  printf '%s' "$m"
}

# 已装过 che 且设了加速地址：直接沿用
MIRROR="$(sed -n 's/.*"mirror": *"\([^"]*\)".*/\1/p' /etc/che/state.json 2>/dev/null | head -n1)"
URL="${BASE}/che-linux-${ARCH}"
if [ -n "$MIRROR" ]; then
  fetch_wait "${MIRROR}${URL}" "$TMP/che" 0 || die "通过加速地址下载失败，可换个加速地址后重试。"
elif ! fetch_wait "$URL" "$TMP/che" 30; then
  # 直连 30 秒没下完（或连不上）：问要不要填加速地址
  if [ -r /dev/tty ]; then
    printf '  \033[1;38;5;214m!\033[0m 从 GitHub 下载太慢或连不上。\n'
    while :; do
      printf '  请输入 GitHub 加速地址（回车继续直连）: '
      read -r input </dev/tty || input=""
      [ -n "$input" ] || break
      if MIRROR="$(normalize_mirror "$input")"; then
        break
      fi
      MIRROR=""
      printf '  \033[1;38;5;214m!\033[0m 加速地址应以 http:// 或 https:// 开头。\n'
    done
  fi
  if [ -n "$MIRROR" ]; then
    fetch_wait "${MIRROR}${URL}" "$TMP/che" 0 || die "通过加速地址下载失败，可换个加速地址后重试。"
  else
    fetch_wait "$URL" "$TMP/che" 0 || die "下载失败，请检查服务器网络后重试。"
  fi
fi
ok "che 下载完成"
fetch "${BASE}/sha256sum.txt" "$TMP/sha256sum.txt" || die "连不上 GitHub，无法核对下载的文件是否完整、可信，为安全起见已取消。"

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

# 把加速地址交给 che，第一次建清单时记下，之后下载 sing-box 等都会用它
[ -z "$MIRROR" ] || export CHE_MIRROR="$MIRROR"
if [ -r /dev/tty ] && [ -w /dev/tty ]; then
  exec "$TARGET" </dev/tty >/dev/tty 2>&1
fi
say "输入 che 打开菜单。"
