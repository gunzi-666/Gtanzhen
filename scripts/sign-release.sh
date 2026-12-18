#!/usr/bin/env bash
# 只传入制品路径，私钥由 PROBE_SIGNING_KEY_FILE 指定并放在发布目录以外。
# PROBE_SIGNING_KEY_FILE=/path/to/key.pem bash scripts/sign-release.sh dist-bin/probe-{agent,server}-*
set -euo pipefail

if [[ $# == 0 || -z "${PROBE_SIGNING_KEY_FILE:-}" || ! -f "${PROBE_SIGNING_KEY_FILE:-}" ]]; then
  echo '请设置 PROBE_SIGNING_KEY_FILE 指向 Ed25519 私钥文件，并传入要签名的制品路径。' >&2
  exit 1
fi
umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/probe-sign.XXXXXXXX")
tmp_sig=''
cleanup() {
  if [[ -n "$tmp_sig" ]]; then rm -f -- "$tmp_sig"; fi
  rm -rf -- "$work"
}
trap cleanup EXIT

openssl pkey -in "$PROBE_SIGNING_KEY_FILE" -pubout -out "$work/public.pem"
if ! openssl pkey -pubin -in "$work/public.pem" -text_pub -noout | grep -qi '^ED25519 '; then
  echo '签名密钥必须为 Ed25519。' >&2
  exit 1
fi

for artifact in "$@"; do
  [[ "$artifact" == *.sig ]] && continue
  name=${artifact##*/}
  if [[ ! "$name" =~ ^probe-(agent|server)-[a-z0-9]+-[a-z0-9_]+(\.exe)?$ ||
        ! -f "$artifact" || ! -s "$artifact" || "$artifact" -ef "$PROBE_SIGNING_KEY_FILE" ]]; then
    echo '只接受有效的 probe-{agent,server}-系统-架构[.exe] 发布文件。' >&2
    exit 1
  fi

  # 与 sha256sum 在制品目录内对单个文件生成的行一致，签名绑定文件名。
  checksum=$(openssl dgst -sha256 -r < "$artifact")
  printf '%s  %s\n' "${checksum%% *}" "$name" > "$work/message"
  tmp_sig=$(mktemp "${artifact}.sig.XXXXXXXX")
  openssl pkeyutl -sign -rawin -inkey "$PROBE_SIGNING_KEY_FILE" -in "$work/message" -out "$tmp_sig"
  openssl pkeyutl -verify -rawin -pubin -inkey "$work/public.pem" -in "$work/message" -sigfile "$tmp_sig" >/dev/null
  chmod 0644 "$tmp_sig"
  mv -f -- "$tmp_sig" "$artifact.sig"
  tmp_sig=''
  echo "已签名 $name.sig"
done
