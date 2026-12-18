#!/usr/bin/env bash
# Linux + systemd 入口。校验本地同目录或下载的安装程序后才运行。
set -euo pipefail
umask 077
repo=${REPO:-gunzi-666/Gtanzhen}
[[ $repo =~ ^[a-zA-Z0-9_-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$ ]] || { echo '仓库名不合法' >&2; exit 1; }
expected='0644d5c374f5d50a0bd21755b78c2d32b1fbfc0e98250cfa6afea4452bd257bf'
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
installer="$tmp/installer-v2.sh"
local_copy="$(dirname -- "$0")/installer-v2.sh"
if [[ -f $local_copy ]]; then
  cp -- "$local_copy" "$installer"
else
  url="https://raw.githubusercontent.com/$repo/main/scripts/installer-v2.sh"
  if command -v curl >/dev/null 2>&1; then
    curl --proto '=https' --proto-redir '=https' --max-time 60 -fsSL "$url" -o "$installer"
  else
    wget --https-only -O "$installer" "$url"
  fi
fi
actual=$(sha256sum "$installer")
[[ ${actual%% *} == "$expected" ]] || { echo '安装程序校验失败，请从可信仓库重新下载脚本。' >&2; exit 1; }
bash "$installer" install-server "$@"
