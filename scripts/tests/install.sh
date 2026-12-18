#!/usr/bin/env bash
# 纯本地回归。只读源码，在临时目录生成配置；不调用真实 systemd，不执行下载的制品。
set -euo pipefail
scripts=$(cd "$(dirname "$0")/.." && pwd)
if [[ ${1:-} == --fixture ]]; then
  shift
  # shellcheck source=../installer-v2.sh
  source "$scripts/installer-v2.sh"
  : "${FIXTURE:?need fixture directory}"
  OPT_ROOT="$FIXTURE/opt"
  UNITS="$FIXTURE/units"
  SELF_PATH="$FIXTURE/bin/gtanzhen"
  download() { cp "$FIXTURE/release/${1##*/}" "$2"; }
  systemctl() {
    if [[ $1 == restart && ${REJECT_NEW:-} == 1 ]]; then
      ! grep -q 'broken fixture' "$OPT_ROOT/$2/probe-agent"
    else
      return 0
    fi
  }
  sleep() { :; }
  uname() { echo x86_64; }
  install_self() { :; }
  setup "$@"
  exit 0
fi
unset SECRET SERVER NAME ADMIN_USER ADMIN_PASS PORT PROBE_ALLOW_INSECURE_WS PROBE_ALLOW_INSECURE_HTTP PROBE_TRUSTED_PROXIES PROBE_UPGRADE_KEY_FILE PROBE_PASS_FILE PROBE_SECRET_FILE PROBE_ALLOW_UNSIGNED_UPGRADE
FIXTURE=$(mktemp -d)
export FIXTURE
trap 'rm -rf -- "$FIXTURE"' EXIT
mkdir -p "$FIXTURE"/{release,units,opt}
agent="$FIXTURE/release/probe-agent-linux-amd64"
server="$FIXTURE/release/probe-server-linux-amd64"
echo 'agent fixture' > "$agent"
echo 'panel fixture' > "$server"
setup_mock() { bash "$0" --fixture "$@" >>"$FIXTURE/log" 2>&1; }
reject() { if setup_mock "$@"; then echo '意外接受了无效的安装参数或制品' >&2; exit 1; fi; }
private() { [[ $(LC_ALL=C ls -ld "$1" | cut -c1-10) == -rw------- ]]; }

# 三个入口在执行共享脚本之前校验其固定摘要。
checksum=$(sha256sum "$scripts/installer-v2.sh")
for wrapper in install-agent install-server gtanzhen; do
  grep -Fq "expected='${checksum%% *}'" "$scripts/$wrapper.sh"
done

url=wss://example.invalid/api/agent
reject agent install ws://example.invalid/api/agent test
reject agent install "$url" test --name '../bad'
reject agent install "$url" test --name
reject agent install "$url" test --secret-stdin </dev/null
reject agent install 'wss://example.invalid/a b' test
ADMIN_PASS=too-short reject server install
PORT=123456 reject server install

printf 'fixtureSecret-0\n' | setup_mock agent install "$url" --secret-stdin --name hk --disable-command
dir="$FIXTURE/opt/probe-agent-hk"
unit="$FIXTURE/units/probe-agent-hk.service"
private "$dir/agent.secret"
grep -Fq -- "-secret-file \"$dir/agent.secret\"" "$unit"
grep -Fq -- '-disable-command' "$unit"
grep -Fxq 'fixtureSecret-0' "$dir/agent.secret"

# 使用临时 Ed25519 密钥签名两个测试文件，升级后无需再次指定密钥。
openssl genpkey -algorithm Ed25519 -out "$FIXTURE/key"
openssl pkey -in "$FIXTURE/key" -pubout -out "$FIXTURE/key.pub"
sign() { PROBE_SIGNING_KEY_FILE="$FIXTURE/key" bash "$scripts/sign-release.sh" "$agent" "$server" >/dev/null; }
sign
PROBE_UPGRADE_KEY_FILE="$FIXTURE/key.pub" setup_mock agent upgrade --name hk
cmp "$dir/upgrade.pub" "$FIXTURE/key.pub"
grep -Fq -- '-upgrade-key-file' "$unit"
grep -Fq -- '-disable-command' "$unit"
echo 'tampered' >"$agent"
reject agent upgrade --name hk
PROBE_ALLOW_UNSIGNED_UPGRADE=1 reject agent upgrade --name hk
grep -Fxq 'agent fixture' "$dir/probe-agent"
echo 'broken fixture' >"$agent"
sign
REJECT_NEW=1 reject agent install "$url" new-fixture-secret --name hk
grep -Fxq 'agent fixture' "$dir/probe-agent"
grep -Fxq 'fixtureSecret-0' "$dir/agent.secret"

printf 'ExecStart=/opt/probe-agent/probe-agent -server "%s" -secret "legacySecret" -disable-command\n' "$url" >"$FIXTURE/units/probe-agent.service"
mkdir "$FIXTURE/opt/probe-agent"
echo 'previous' >"$FIXTURE/opt/probe-agent/probe-agent"
reject agent upgrade
PROBE_ALLOW_UNSIGNED_UPGRADE=1 setup_mock agent upgrade
private "$FIXTURE/opt/probe-agent/agent.secret"
grep -Fxq legacySecret "$FIXTURE/opt/probe-agent/agent.secret"

ADMIN_PASS=fixturePass-123 PROBE_TRUSTED_PROXIES=127.0.0.1/32,::1 PROBE_UPGRADE_KEY_FILE="$FIXTURE/key.pub" setup_mock server install
private "$FIXTURE/opt/probe/admin.pass"
grep -Fxq fixturePass-123 "$FIXTURE/opt/probe/admin.pass"
grep -Fq 'PROBE_ALLOW_INSECURE_HTTP=0' "$FIXTURE/units/probe-server.service"
PORT=9000 ADMIN_PASS=fixturePass-234 setup_mock server config
grep -Fq 'PROBE_ADDR=:9000' "$FIXTURE/units/probe-server.service"
grep -Fq 'PROBE_TRUSTED_PROXIES=127.0.0.1/32,::1' "$FIXTURE/units/probe-server.service"
grep -Fxq fixturePass-234 "$FIXTURE/opt/probe/admin.pass"
mv "$FIXTURE/opt/probe/upgrade.pub" "$FIXTURE/missing"
PROBE_ALLOW_UNSIGNED_UPGRADE=1 reject server upgrade
reject server config
mv "$FIXTURE/missing" "$FIXTURE/opt/probe/upgrade.pub"
rm "$FIXTURE/opt/probe/admin.pass"
printf 'Environment=PROBE_ADDR=:7777\nEnvironment=PROBE_PASS=legacySecretLong\n' > "$FIXTURE/units/probe-server.service"
setup_mock server upgrade
private "$FIXTURE/opt/probe/admin.pass"
grep -Fxq legacySecretLong "$FIXTURE/opt/probe/admin.pass"
grep -Fxq 'Environment=PROBE_ADDR=:7777' "$FIXTURE/units/probe-server.service"
if grep -Eq 'fixtureSecret|legacySecret|fixturePass|new-fixture-secret' "$FIXTURE/log" "$FIXTURE"/units/*; then
  echo '安装日志或 systemd unit 含明文凭据' >&2
  exit 1
fi
echo '临时安装配置、迁移、验签、拒绝降级和回滚检查通过'
