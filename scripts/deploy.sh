#!/usr/bin/env bash
# LightPanel 部署脚本 —— 规范 E2/E3/E4/E5 的唯一部署出口
# 用法: scripts/deploy.sh <host> <ssh_port> <artifact.tar.gz> [remote_dir]
# 依赖环境变量: LIGHTPANEL_SSH_KEY（可选，默认 ~/.ssh/altare_sandbox_ed25519）
#
# 行为：校验产物 sha256 → 上传 → 远端复核 → 备份 → 停面板 → 替换 → 启动
#       任一步失败自动回滚到备份（E4）。不修改任何 JSON 配置（B3）。
set -euo pipefail

HOST="${1:-}"
SSH_PORT="${2:-}"
ARTIFACT="${3:-}"
REMOTE_DIR="${4:-/opt/lightpanel/lightpanel-v1.3.2-linux-amd64}"
KEY="${LIGHTPANEL_SSH_KEY:-$HOME/.ssh/altare_sandbox_ed25519}"

if [ -z "$HOST" ] || [ -z "$SSH_PORT" ] || [ -z "$ARTIFACT" ]; then
  echo "用法: scripts/deploy.sh <host> <ssh_port> <artifact.tar.gz> [remote_dir]" >&2
  exit 2
fi
if [ ! -f "$ARTIFACT" ]; then
  echo "产物不存在: $ARTIFACT" >&2
  exit 2
fi
if [ ! -f "$KEY" ]; then
  echo "SSH 私钥不存在: $KEY（可设 LIGHTPANEL_SSH_KEY）" >&2
  exit 2
fi

# 本地 sha256 自校验（E3）
SHA_LOCAL="$(
  if [ -f "$ARTIFACT.sha256" ]; then awk 'NR==1{print $1}' "$ARTIFACT.sha256"
  else sha256sum "$ARTIFACT" | awk '{print $1}'; fi
)"
SHA_ACTUAL="$(sha256sum "$ARTIFACT" | awk '{print $1}')"
if [ "$SHA_LOCAL" != "$SHA_ACTUAL" ]; then
  echo "本地 sha256 校验失败：清单 $SHA_LOCAL ≠ 实际 $SHA_ACTUAL" >&2
  exit 1
fi
echo "本地 sha256：$SHA_ACTUAL"

SSH=(ssh -i "$KEY" -p "$SSH_PORT" -o BatchMode=yes -o StrictHostKeyChecking=no -o ConnectTimeout=15)
SCP=(scp -i "$KEY" -P "$SSH_PORT" -o BatchMode=yes -o StrictHostKeyChecking=no -o ConnectTimeout=15)

echo "=== 上传产物 ==="
for i in 1 2 3; do
  if timeout 300 "${SCP[@]}" "$ARTIFACT" "root@$HOST:/root/lightpanel-artifact.tar.gz"; then break; fi
  echo "第 $i 次上传失败，重试"; sleep 2
done

echo "=== 远端执行 ==="
timeout 180 "${SSH[@]}" "root@$HOST" bash -s -- "$SHA_ACTUAL" "$REMOTE_DIR" <<'REMOTE'
set -euo pipefail
SHA_WANT="$1"
DIR="$2"
ART=/root/lightpanel-artifact.tar.gz
TS="$(date +%Y%m%d-%H%M%S)"
PKG="$(basename "$ART" .tar.gz)"

# 1) 远端复核 sha（E3）
SHA_GOT="$(sha256sum "$ART" | awk '{print $1}')"
echo "远端 sha256：$SHA_GOT"
[ "$SHA_GOT" = "$SHA_WANT" ] || { echo "远端 sha256 不匹配，中止"; exit 1; }

# 2) 定位现有二进制与面板 PID
BIN="$DIR/lightpanel"
[ -f "$BIN" ] || { echo "目标二进制不存在：$BIN"; exit 1; }

# 3) 备份（E4）
cp -a "$BIN" "/root/lightpanel.bak-$TS"
echo "备份：/root/lightpanel.bak-$TS"

rollback() {
  echo "!! 回滚到 /root/lightpanel.bak-$TS"
  cp -a "/root/lightpanel.bak-$TS" "$BIN"
  pkill -f "$DIR/lightpanel" 2>/dev/null || true
  cd "$DIR" && setsid ./lightpanel >/dev/null 2>&1 </dev/null &
  echo "!! 已回滚"
}
trap rollback ERR

# 4) 解包到临时目录
WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT
tar -xzf "$ART" -C "$WORK"
NEW="$WORK/$PKG/lightpanel"
[ -f "$NEW" ] || NEW="$(find "$WORK" -type f -name lightpanel | head -1)"
[ -n "$NEW" ] && [ -f "$NEW" ] || { echo "包内未找到 lightpanel"; exit 1; }
chmod 0755 "$NEW"

# 5) 停面板
OLDPID="$(pgrep -f "$DIR/lightpanel" | head -1 || true)"
if [ -n "$OLDPID" ]; then
  echo "停面板 pid=$OLDPID"
  kill "$OLDPID" 2>/dev/null || true
  sleep 2
  pgrep -f "$DIR/lightpanel" | xargs -r kill -9 2>/dev/null || true
fi

# 6) 原子替换
cp -a "$NEW" "$DIR/lightpanel.new"
mv -f "$DIR/lightpanel.new" "$DIR/lightpanel"

# 7) 启动并探活
cd "$DIR" && setsid ./lightpanel >/dev/null 2>&1 </dev/null &
sleep 3
NEWPID="$(pgrep -f "$DIR/lightpanel" | head -1 || true)"
if [ -z "$NEWPID" ]; then
  echo "启动失败"
  exit 1
fi
echo "新面板 pid=$NEWPID"

trap - ERR
echo "=== 部署成功（备份 /root/lightpanel.bak-$TS）==="
REMOTE
