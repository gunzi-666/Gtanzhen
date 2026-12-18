#!/usr/bin/env bash
# 安装和菜单共用的 Linux + systemd 实现。三个引导脚本校验此文件的摘要。
# 修改时需同步摘要；发布后的新实现请更换文件版本并保留旧文件，兼容已下载的入口。
set -euo pipefail
umask 077
export LC_ALL=C
REPO=${REPO:-gunzi-666/Gtanzhen}
VERSION_TAG=${VERSION:-latest}
OPT_ROOT=/opt
UNITS=/etc/systemd/system
SELF_PATH=/usr/local/bin/gtanzhen

fail() { printf '错误：%s\n' "$*" >&2; exit 1; }
warn() { printf '注意：%s\n' "$*" >&2; }
download() {
  if command -v curl >/dev/null 2>&1; then
    curl --proto '=https' --proto-redir '=https' --max-time 180 -fsSL "$1" -o "$2"
  else
    wget --https-only -O "$2" "$1"
  fi
}
valid_name() { [[ $1 =~ ^[a-zA-Z0-9_-]{1,64}$ ]] || fail '实例名仅支持 1–64 位字母、数字、下划线、短横线'; }
valid_port() { [[ $1 =~ ^[0-9]{1,5}$ ]] && (( 10#$1 >= 1 && 10#$1 <= 65535 )); }
validate_ws() {
  local ws_re='^(wss?)://([A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\])(:([0-9]+))?(/[a-zA-Z0-9_.~/-]*)?$'
  [[ $SERVER =~ $ws_re ]] || fail '面板地址应为 wss://域名/api/agent'
  local protocol=${BASH_REMATCH[1]} host=${BASH_REMATCH[2]} port=${BASH_REMATCH[4]:-}
  [[ -z $port ]] || valid_port "$port" || fail '面板地址端口无效'
  if [[ $protocol == ws && $host != localhost && $host != 127.0.0.1 && $host != '[::1]' ]]; then
    # 升级沿用原有地址，不能因为老节点用明文就拒绝升级。
    [[ $ALLOW_WS == 1 || $MODE == upgrade ]] || fail '请改用 wss://，仅隔离网络可显式设置 PROBE_ALLOW_INSECURE_WS=1'
    warn '使用明文 WebSocket，通信内容未加密，建议改用 wss://。'
    ALLOW_WS=1
  fi
}

# 只读取脚本所管理的单行字段，旧配置从不作为 shell 代码执行。
unit_env() { if [[ -f $UNIT ]]; then sed -n "s/^Environment=$1=//p" "$UNIT"; fi; }
read_line() { IFS= read -r "$1" || [[ -n ${!1} ]]; }
agent_args() {
  local from_stdin=0 name=${NAME:-} line='' arg
  SERVER=${SERVER:-}
  VALUE=${SECRET:-}
  unset SECRET
  ALLOW_WS=${PROBE_ALLOW_INSECURE_WS:-0}
  DISABLE_COMMAND=0
  DISABLE_UPGRADE=0
  while (( $# )); do
    arg=$1; shift
    case $arg in
      --secret-stdin) from_stdin=1 ;;
      --disable-command) DISABLE_COMMAND=1 ;;
      --disable-upgrade) DISABLE_UPGRADE=1 ;;
      --allow-insecure-ws) ALLOW_WS=1 ;;
      --name) (( $# > 0 )) || fail '缺少实例名'; name=$1; shift; valid_name "$name" ;;
      --name=*) name=${arg#--name=}; valid_name "$name" ;;
      -*) fail '未知安装选项' ;;
      *) if [[ -z $SERVER ]]; then SERVER=$arg
         elif [[ -z $VALUE ]]; then VALUE=$arg; warn '推荐使用 --secret-stdin 传入密钥。'
         else fail '位置参数过多'; fi ;;
    esac
  done
  [[ -z $name ]] || valid_name "$name"
  SVC="probe-agent${name:+-$name}"
  DIR="$OPT_ROOT/$SVC"
  UNIT="$UNITS/$SVC.service"
  CRED=agent.secret
  if (( from_stdin )); then
    [[ -z $VALUE ]] || fail '密钥只能来自一个来源'
    read_line VALUE || fail '未从标准输入读取到密钥'
  elif [[ -n ${PROBE_SECRET_FILE:-} ]]; then
    [[ -z $VALUE ]] || fail '密钥只能来自一个来源'
    VALUE=$(cat -- "$PROBE_SECRET_FILE")
  fi
  if [[ -f $UNIT ]]; then
    line=$(sed -n 's/^ExecStart=//p' "$UNIT")
    if [[ -z $SERVER ]]; then SERVER=$(sed -n 's/.* -server "\([^"]*\)".*/\1/p' <<< "$line"); fi
    # 重装和升级时不隐式恢复被管理员关闭的功能。
    if [[ $line == *' -disable-command'* ]]; then DISABLE_COMMAND=1; fi
    if [[ $line == *' -disable-upgrade'* ]]; then DISABLE_UPGRADE=1; fi
    if [[ $line == *' -allow-insecure-ws'* ]]; then ALLOW_WS=1; fi
    if [[ -z $VALUE && $MODE == upgrade ]]; then
      if [[ -f $DIR/$CRED ]]; then
        VALUE=$(cat -- "$DIR/$CRED")
      else
        VALUE=$(sed -n 's/.* -secret "\([^"]*\)".*/\1/p' <<< "$line")
      fi
    fi
  fi
  validate_ws
  [[ $VALUE =~ ^[a-zA-Z0-9_-]+$ && ${#VALUE} -le 256 ]] || fail 'Agent 密钥缺失或格式错误'
}

server_args() {
  SVC=probe-server
  DIR="$OPT_ROOT/probe"
  UNIT="$UNITS/$SVC.service"
  CRED=admin.pass
  local port user allow proxies
  port=$(unit_env PROBE_ADDR)
  user=$(unit_env PROBE_USER)
  allow=$(unit_env PROBE_ALLOW_INSECURE_HTTP)
  proxies=$(unit_env PROBE_TRUSTED_PROXIES)
  PORT=${PORT:-${port#:}}; PORT=${PORT:-8008}
  ADMIN_USER=${ADMIN_USER:-${user:-admin}}
  ALLOW_HTTP=${PROBE_ALLOW_INSECURE_HTTP:-${allow:-0}}
  TRUSTED=${PROBE_TRUSTED_PROXIES-$proxies}
  valid_port "$PORT" || fail '监听端口无效'
  [[ $ADMIN_USER =~ ^[a-zA-Z0-9_@.-]{1,128}$ ]] || fail '管理员用户名无效'
  [[ $ALLOW_HTTP == 0 || $ALLOW_HTTP == 1 ]] || fail 'PROBE_ALLOW_INSECURE_HTTP 应为 0 或 1'
  [[ -z $TRUSTED || $TRUSTED =~ ^[a-fA-F0-9:.,/]+$ ]] || fail '可信代理应为 IP 或 CIDR 列表'
  [[ $ALLOW_HTTP == 0 ]] || warn '已显式允许明文 HTTP/WS，仅用于隔离网络。'
  VALUE=${ADMIN_PASS:-}
  unset ADMIN_PASS
  if [[ -z $VALUE ]]; then
    if [[ -n ${PROBE_PASS_FILE:-} ]]; then VALUE=$(cat -- "$PROBE_PASS_FILE")
    elif [[ -f $DIR/$CRED ]]; then VALUE=$(cat -- "$DIR/$CRED")
    elif [[ -f $UNIT ]]; then VALUE=$(unit_env PROBE_PASS)
    else VALUE=$(od -An -N20 -tx1 /dev/urandom | tr -d '[:space:]')
    fi
  fi
  [[ ${#VALUE} -ge 1 && ${#VALUE} -le 4095 && $VALUE != *[[:cntrl:]]* && $VALUE != [[:space:]]* && $VALUE != *[[:space:]] ]] ||
    fail '初始密码需为单行文本，不能以空白开头或结尾。旧版迁移可通过 PROBE_PASS_FILE 提供新初始密码。'
  # 沿用旧配置的短口令只提醒，不阻断升级；新装仍要求足够长度。
  if [[ ${#VALUE} -lt 12 ]]; then
    [[ $MODE != install ]] || fail '初始密码至少 12 字节，可用 PROBE_PASS_FILE 提供。'
    warn '沿用的管理员初始密码短于 12 字节，请尽快在后台修改。'
  fi
}

write_unit() {
  local options=''
  {
    printf '[Unit]\nDescription=Probe %s\nAfter=network.target\n\n[Service]\nType=simple\nUMask=0077\n' "$SVC"
    if [[ $BIN == probe-server ]]; then
      if [[ -f $DIR/upgrade.pub || -f $STAGE/upgrade.pub ]]; then printf '# PROBE_UPGRADE_KEY_FILE=%s/upgrade.pub\n' "$DIR"; fi
      printf 'WorkingDirectory=%s\nEnvironment=PROBE_ADDR=:%s\nEnvironment=PROBE_DB=%s/probe.db\n' "$DIR" "$PORT" "$DIR"
      printf 'Environment=PROBE_USER=%s\nEnvironment=PROBE_ALLOW_INSECURE_HTTP=%s\nEnvironment=PROBE_TRUSTED_PROXIES=%s\n' "$ADMIN_USER" "$ALLOW_HTTP" "$TRUSTED"
      printf 'ExecStart=%s/%s -pass-file "%s/%s"\n' "$DIR" "$BIN" "$DIR" "$CRED"
    else
      if [[ $DISABLE_COMMAND == 1 ]]; then options+=' -disable-command'; fi
      if [[ $DISABLE_UPGRADE == 1 ]]; then options+=' -disable-upgrade'; fi
      if [[ $ALLOW_WS == 1 ]]; then options+=' -allow-insecure-ws'; fi
      if [[ -f $DIR/upgrade.pub || -f $STAGE/upgrade.pub ]]; then options+=" -upgrade-key-file $DIR/upgrade.pub"; fi
      printf 'ExecStart=%s/%s -server "%s" -secret-file "%s/%s"%s\n' "$DIR" "$BIN" "$SERVER" "$DIR" "$CRED" "$options"
    fi
    printf 'Restart=always\nRestartSec=5\nTimeoutStopSec=10\n\n[Install]\nWantedBy=multi-user.target\n'
  } > "$STAGE/unit"
}

stage_release() {
  local arch release url name digest key=${PROBE_UPGRADE_KEY_FILE:-}
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    armv7l|armv6l|arm) arch=arm ;;
    *) fail '不支持的架构' ;;
  esac
  name="$BIN-linux-$arch"
  [[ $REPO =~ ^[a-zA-Z0-9_-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$ && $VERSION_TAG =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.+-]*$ ]] || fail '仓库或发布版本无效'
  release=latest/download
  if [[ $VERSION_TAG != latest ]]; then release="download/$VERSION_TAG"; fi
  url="https://github.com/$REPO/releases/$release/$name"

  # 已固定公钥后，不能用空配置或换一把未知密钥绕开验证。
  if [[ -e $DIR/upgrade.pub ]]; then
    [[ -z $key ]] || cmp -s "$key" "$DIR/upgrade.pub" || fail '请先由管理员核实并更新本机升级公钥'
    key="$DIR/upgrade.pub"
  fi
  if [[ -n $key ]]; then
    [[ -f $key ]] || fail '找不到升级公钥'
    cp -- "$key" "$STAGE/upgrade.pub"
    openssl pkey -pubin -in "$STAGE/upgrade.pub" -text_pub -noout | grep -qi '^ED25519 ' || fail '升级公钥必须为 Ed25519'
    download "$url.sig" "$STAGE/signature"
  else
    # 从未固定过公钥的实例按旧方式升级，否则存量机器连第一次迁移都做不了。
    warn '未配置升级公钥，本次不验证发布签名。建议后续用 PROBE_UPGRADE_KEY_FILE 固定可信公钥。'
  fi
  printf '下载 %s ...\n' "$name"
  download "$url" "$STAGE/$BIN"
  if [[ -n $key ]]; then
    digest=$(sha256sum "$STAGE/$BIN")
    printf '%s  %s\n' "${digest%% *}" "$name" > "$STAGE/message"
    openssl pkeyutl -verify -rawin -pubin -inkey "$STAGE/upgrade.pub" -in "$STAGE/message" -sigfile "$STAGE/signature" >/dev/null || fail '发布签名无效，已取消安装'
  fi
  [[ -s $STAGE/$BIN ]] || fail '下载文件为空'
  chmod 0755 "$STAGE/$BIN"
}

# 二进制、凭据和 unit 作为一组切换。启动失败则恢复旧文件，重载旧服务。
finish_setup() {
  local status=$?
  trap - EXIT
  if [[ $status != 0 && $CHANGING == 1 ]]; then
    set +e
    warn '启动失败，正在回滚。'
    local item
    for item in "$BIN" "$CRED" upgrade.pub; do
      if [[ -f $STAGE/old-$item ]]; then mv -f "$STAGE/old-$item" "$DIR/$item"
      else rm -f -- "$DIR/$item"; fi
    done
    if [[ -f $STAGE/old-unit ]]; then
      install -m 600 "$STAGE/old-unit" "$UNIT"
      systemctl daemon-reload
      systemctl restart "$SVC" || warn '旧版本重启失败，请检查服务日志。'
    else
      systemctl disable --now "$SVC" >/dev/null 2>&1
      rm -f -- "$UNIT"
      systemctl daemon-reload
    fi
  fi
  rm -rf -- "$STAGE"
  exit "$status"
}

# 仅在独立脚本进程中调用，避免菜单条件语句抑制 set -e。
setup() {
  BIN="probe-$1"
  MODE=$2
  shift 2
  if [[ $BIN == probe-agent ]]; then agent_args "$@"; else server_args; fi
  if [[ $MODE != install ]]; then
    [[ -f $UNIT && -f $DIR/$BIN ]] || fail '该服务尚未安装'
  fi
  if [[ $MODE == config ]] && ! grep -q -- '-pass-file' "$UNIT"; then
    fail '请先升级面板以迁移旧版服务配置'
  fi
  [[ ! -L $DIR && ! -L $UNIT ]] || fail '拒绝使用符号链接作为服务目录或 unit'
  if [[ -f $UNIT && ! -f $DIR/upgrade.pub ]] && grep -Eq -- '-upgrade-key-file|^# PROBE_UPGRADE_KEY_FILE=' "$UNIT"; then
    fail '已配置的升级公钥丢失，请恢复后再操作'
  fi
  mkdir -p "$DIR"
  [[ -O $DIR ]] || fail '服务目录必须由安装用户拥有'
  chmod 0700 "$DIR"
  for item in "$BIN" "$CRED" upgrade.pub; do
    [[ ! -L $DIR/$item ]] || fail '服务文件不允许符号链接'
  done
  STAGE=$(mktemp -d "$DIR/.install.XXXXXXXX")
  CHANGING=0
  trap finish_setup EXIT
  if [[ $MODE != config ]]; then stage_release; fi
  printf '%s\n' "$VALUE" > "$STAGE/$CRED"
  chmod 0600 "$STAGE/$CRED"
  write_unit
  if [[ -f $UNIT ]]; then cp -- "$UNIT" "$STAGE/old-unit"; fi
  for item in "$BIN" "$CRED" upgrade.pub; do
    if [[ -f $DIR/$item ]]; then cp -p -- "$DIR/$item" "$STAGE/old-$item"; fi
  done
  CHANGING=1
  for item in "$BIN" "$CRED" upgrade.pub; do
    if [[ -f $STAGE/$item ]]; then mv -f -- "$STAGE/$item" "$DIR/$item"; fi
  done
  install -m 644 "$STAGE/unit" "$UNIT"
  systemctl daemon-reload
  systemctl enable "$SVC" >/dev/null
  systemctl restart "$SVC"
  sleep 1
  systemctl is-active --quiet "$SVC" || fail '服务启动失败'
  CHANGING=0
  if [[ $MODE != config && -f $STAGE/old-$BIN ]]; then mv -f -- "$STAGE/old-$BIN" "$DIR/$BIN.bak"; fi
  printf '%s 已启动，日志可通过 journalctl -u %s -f 查看。\n' "$SVC" "$SVC"
  if [[ $BIN == probe-server ]]; then
    printf '初始密码文件 %s/%s，已在后台设置的凭据仍以数据库为准。\n' "$DIR" "$CRED"
    printf '监听端口 %s，请配置 HTTPS 反向代理或从本机访问。\n' "$PORT"
    install_self
  fi
}

install_self() {
  if [[ $0 != "$SELF_PATH" ]]; then
    mkdir -p "${SELF_PATH%/*}"
    local tmp
    tmp=$(mktemp "$SELF_PATH.XXXXXXXX")
    install -m 0755 "$0" "$tmp"
    mv -f -- "$tmp" "$SELF_PATH"
    printf '管理命令已安装到 %s。\n' "$SELF_PATH"
  fi
}

list_agents() {
  local unit name
  for unit in "$UNITS"/probe-agent*.service; do
    [[ -f $unit ]] || continue
    name=${unit##*/}
    if [[ $name =~ ^probe-agent(-[a-zA-Z0-9_-]{1,64})?\.service$ ]]; then
      printf '%s\n' "${name%.service}"
    fi
  done
}

pick_agent() {
  local item idx
  local -a services=()
  while IFS= read -r item; do
    services+=("$item")
    printf '%s) %s\n' "${#services[@]}" "$item"
  done < <(list_agents)
  if [[ ${#services[@]} == 0 ]]; then warn '尚未安装 Agent'; return 1; fi
  read -rp '选择实例编号: ' idx || return 1
  [[ $idx =~ ^[1-9][0-9]{0,6}$ ]] && ((idx <= ${#services[@]})) || return 1
  PICK=${services[idx-1]}
}

interactive_server() {
  local mode=$1 port user pass
  UNIT="$UNITS/probe-server.service"
  port=$(unit_env PROBE_ADDR); port=${port#:}
  user=$(unit_env PROBE_USER)
  read -rp "监听端口 [${port:-8008}]: " PORT
  read -rp "管理员用户名 [${user:-admin}]: " ADMIN_USER
  read -rsp '初始密码 [留空保留，首次安装则随机生成]: ' pass
  printf '\n'
  PORT=$PORT ADMIN_USER=$ADMIN_USER ADMIN_PASS=$pass bash "$0" "$mode-server"
}

interactive_agent() {
  local name server secret dis no_upgrade
  local -a opts=(--secret-stdin)
  read -rp 'Agent 实例名 [回车表示默认实例]: ' name
  if [[ -n $name ]]; then valid_name "$name"; opts+=(--name "$name"); fi
  if [[ -f "$UNITS/probe-agent${name:+-$name}.service" ]]; then
    read -rp '已有此实例，覆盖重装？(y/N): ' dis
    [[ $dis == y || $dis == Y ]] || return 0
  fi
  read -rp '面板地址（wss://域名/api/agent）: ' server
  read -rsp '本机 Agent 密钥: ' secret
  printf '\n'
  read -rp '禁用远程命令？(y/N): ' dis
  read -rp '禁用自升级？(y/N): ' no_upgrade
  if [[ $dis == y || $dis == Y ]]; then opts+=(--disable-command); fi
  if [[ $no_upgrade == y || $no_upgrade == Y ]]; then opts+=(--disable-upgrade); fi
  printf '%s\n' "$secret" | bash "$0" install-agent "$server" "${opts[@]}"
}

upgrade_agents() {
  local -a services=()
  local answer svc
  while IFS= read -r svc; do services+=("$svc"); done < <(list_agents)
  if [[ ${#services[@]} == 0 ]]; then warn '尚未安装 Agent'; return 1; fi
  if (( ${#services[@]} > 1 )); then
    read -rp '升级全部实例？(Y/n): ' answer
    if [[ $answer == n || $answer == N ]]; then pick_agent || return 1; services=("$PICK"); fi
  fi
  for svc in "${services[@]}"; do
    if [[ $svc == probe-agent ]]; then bash "$0" upgrade-agent
    else bash "$0" upgrade-agent --name "${svc#probe-agent-}"; fi
  done
}

svc_menu() {
  local c
  read -rp '1) 启动  2) 停止  3) 重启  4) 状态  5) 实时日志  0) 返回: ' c
  case $c in
    1) systemctl start "$1" ;;
    2) systemctl stop "$1" ;;
    3) systemctl restart "$1" ;;
    4) systemctl show "$1" -p ActiveState -p SubState -p MainPID ;;
    5) journalctl -u "$1" -f ;;
  esac
}

uninstall() {
  local svc=$1 dir="$OPT_ROOT/$1" c
  if [[ $svc == probe-server ]]; then dir="$OPT_ROOT/probe"; fi
  read -rp "确认卸载 $svc 并移除其本地数据？(y/N): " c
  [[ $c == y || $c == Y ]] || return 0
  systemctl disable --now "$svc" || return 1
  rm -f -- "$UNITS/$svc.service"
  rm -rf -- "$dir"
  systemctl daemon-reload
}

show_version() {
  local svc
  printf '管理脚本仓库 %s\n' "$REPO"
  if [[ -x $OPT_ROOT/probe/probe-server ]]; then
    printf '面板 '; "$OPT_ROOT/probe/probe-server" -version
  fi
  while IFS= read -r svc; do
    if [[ -x $OPT_ROOT/$svc/probe-agent ]]; then printf '%s ' "$svc"; "$OPT_ROOT/$svc/probe-agent" -version; fi
  done < <(list_agents)
}

menu() {
  local opt
  while true; do
    cat <<'MENU'

======== Gtanzhen 探针管理 ========
 1) 安装 / 重装面板     6) 安装 Agent 实例
 2) 升级面板            7) 升级 Agent
 3) 修改面板配置        8) Agent 服务控制
 4) 面板服务控制        9) 卸载 Agent 实例
 5) 卸载面板           10) 显示版本信息
 0) 退出
MENU
    read -rp '请选择: ' opt || return 0
    case $opt in
      1) interactive_server install ;;
      2) bash "$0" upgrade-server ;;
      3) interactive_server config ;;
      4) svc_menu probe-server ;;
      5) uninstall probe-server ;;
      6) interactive_agent ;;
      7) upgrade_agents ;;
      8) pick_agent && svc_menu "$PICK" ;;
      9) pick_agent && uninstall "$PICK" ;;
      10) show_version ;;
      0) return 0 ;;
      *) warn '无效选择' ;;
    esac || warn '本次操作没有完成。'
  done
}

main() {
  [[ $(id -u) == 0 ]] || fail '请用 root 运行管理程序'
  local action=${1:-menu}
  if (( $# )); then shift; fi
  case $action in
    install-agent|upgrade-agent) setup agent "${action%-agent}" "$@" ;;
    install-server|upgrade-server|config-server) setup server "${action%-server}" "$@" ;;
    menu) install_self; menu ;;
    *) fail '未知管理操作' ;;
  esac
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then main "$@"; fi
