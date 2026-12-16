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

# 从产物名取版本（lightpanel-v1.3.2-alt.3-linux-amd64.tar.gz → v1.3.2-alt.3），
# 用于远端探活时核对 /health 返回的版本，确保新二进制真的生效。
VERSION="$(
  basename "$ARTIFACT" .tar.gz |
    sed -n 's/^lightpanel-\(.*\)-linux-[a-z0-9]*$/\1/p'
)"
[ -n "$VERSION" ] || { echo "无法从产物名解析版本：$ARTIFACT" >&2; exit 2; }
echo "目标版本：$VERSION"

SSH=(ssh -i "$KEY" -p "$SSH_PORT" -o BatchMode=yes -o StrictHostKeyChecking=no -o ConnectTimeout=15)
SCP=(scp -i "$KEY" -P "$SSH_PORT" -o BatchMode=yes -o StrictHostKeyChecking=no -o ConnectTimeout=15)
# 可选：经 HTTP 代理连接（如 Altare 沙盒需走本机 Clash）。值会作为 -o ProxyCommand=... 透传。
if [ -n "${LIGHTPANEL_SSH_PROXY:-}" ]; then
  SSH+=(-o "ProxyCommand=$LIGHTPANEL_SSH_PROXY")
  SCP+=(-o "ProxyCommand=$LIGHTPANEL_SSH_PROXY")
fi

echo "=== 上传产物 ==="
for i in 1 2 3; do
  if timeout 300 "${SCP[@]}" "$ARTIFACT" "root@$HOST:/root/lightpanel-artifact.tar.gz"; then break; fi
  echo "第 $i 次上传失败，重试"; sleep 2
done

echo "=== 远端执行 ==="
timeout 180 "${SSH[@]}" "root@$HOST" bash -s -- "$SHA_ACTUAL" "$REMOTE_DIR" "$VERSION" "${LIGHTPANEL_DISK_QUOTA_MB:-}" "${LIGHTPANEL_MEM_LIMIT_MB:-}" "${LIGHTPANEL_CPU_CORES:-}" <<'REMOTE'
set -euo pipefail
SHA_WANT="$1"
DIR="$2"
VERSION_WANT="$3"
QUOTA_WANT="${4:-}"
MEM_WANT="${5:-}"
CPU_WANT="${6:-}"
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
  # 回滚同样要带端口环境，否则回滚后也起不来（见下方 PANEL_PORT 说明）
  (
    if [ -n "${PANEL_PORT:-}" ]; then export LIGHTPANEL_PORT="$PANEL_PORT"; fi
    if [ -n "${PANEL_HOST:-}" ]; then export LIGHTPANEL_HOST="$PANEL_HOST"; fi
    if [ -n "${PANEL_DATA:-}" ]; then export LIGHTPANEL_DATA_DIR="$PANEL_DATA"; fi
    if [ -n "${PANEL_QUOTA:-}" ]; then export LIGHTPANEL_DISK_QUOTA_MB="$PANEL_QUOTA"; fi
    if [ -n "${PANEL_MEM:-}" ]; then export LIGHTPANEL_MEM_LIMIT_MB="$PANEL_MEM"; fi
    if [ -n "${PANEL_CPU:-}" ]; then export LIGHTPANEL_CPU_CORES="$PANEL_CPU"; fi
    # 密钥必须一起带：漏了它，回滚后的面板解不开任何密文（T3）。
    if [ -n "${PANEL_SECRET:-}" ]; then export LIGHTPANEL_SECRET_KEY="$PANEL_SECRET"; fi
    cd "$DIR" && setsid nohup ./lightpanel >>/root/lp_run.log 2>&1 </dev/null &
  )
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
# 注意：面板在沙盒中以 "./lightpanel" 相对路径启动且 cwd 可能不在 $DIR，
# 用绝对路径 pgrep 匹配不到，反而会命中 SSH 命令自身。改为按 exe 符号链接定位，
# 回退到进程名 + cwd 校验，避免误杀。
find_panel_pids() {
  local pids=""
  for p in $(pgrep -x lightpanel 2>/dev/null || true); do
    local exe cwd head
    exe="$(readlink "/proc/$p/exe" 2>/dev/null || true)"
    cwd="$(readlink "/proc/$p/cwd" 2>/dev/null || true)"
    # argv[0] 判据：在 proot / bwrap / fakechroot 这类沙盒封装下，/proc/PID/exe
    # 指向的是封装器本身、且各平台路径名不同。进程自己报告的 argv[0] 才是
    # 跨平台稳定的信号；pgrep -x 已限定进程名，这里再加一层确认。
    head="$(tr '\0' '\n' < "/proc/$p/cmdline" 2>/dev/null | head -1)"
    case "$head$exe" in
      *lightpanel*) pids="$pids $p" ;;
      *) [ -z "$exe" ] && pids="$pids $p" ;;
    esac
  done
  echo $pids
}
OLDPIDS="$(find_panel_pids)"

# 启动前必须拿到面板实际使用的环境：沙盒用 LIGHTPANEL_PORT=31957 覆盖了默认 31956，
# 而 31956 被 Caddy 占用。漏传环境会让新进程 bind 失败退出，只能等 watchdog 兜底拉起——
# 之前「启动失败」但面板后来又在跑，就是这个原因。
PANEL_PORT=""
PANEL_HOST=""
PANEL_DATA=""
PANEL_QUOTA=""
PANEL_MEM=""
PANEL_CPU=""
PANEL_SECRET=""
if [ -n "$OLDPIDS" ]; then
  for p in $OLDPIDS; do
    PANEL_PORT="$(tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | sed -n 's/^LIGHTPANEL_PORT=//p' | head -1)"
    PANEL_HOST="$(tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | sed -n 's/^LIGHTPANEL_HOST=//p' | head -1)"
    PANEL_DATA="$(tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | sed -n 's/^LIGHTPANEL_DATA_DIR=//p' | head -1)"
    PANEL_QUOTA="$(tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | sed -n 's/^LIGHTPANEL_DISK_QUOTA_MB=//p' | head -1)"
    PANEL_MEM="$(tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | sed -n 's/^LIGHTPANEL_MEM_LIMIT_MB=//p' | head -1)"
    PANEL_CPU="$(tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | sed -n 's/^LIGHTPANEL_CPU_CORES=//p' | head -1)"
    PANEL_SECRET="$(tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | sed -n 's/^LIGHTPANEL_SECRET_KEY=//p' | head -1)"
    [ -n "$PANEL_PORT" ] && break
  done
fi
# 密钥兜底：旧进程没带时，读宿主密钥文件（/root/.lp_secret_key，0600）。
# 用文件而不是让用户每次部署都传参，是因为 watchdog 独立拉起面板时也必须拿到同一把钥匙；
# 两处各自持有一份才是"两套真相"。密钥只进环境变量，绝不进命令行参数（ps 看不到）。
if [ -z "$PANEL_SECRET" ] && [ -f /root/.lp_secret_key ]; then
  PANEL_SECRET="$(head -c 4096 /root/.lp_secret_key | tr -d '\r\n')"
fi
# 平台限额（MiB / 核）：旧进程没带时用部署方传入的值，避免重启后丢失
PANEL_QUOTA="${PANEL_QUOTA:-$QUOTA_WANT}"
PANEL_MEM="${PANEL_MEM:-$MEM_WANT}"
PANEL_CPU="${PANEL_CPU:-$CPU_WANT}"
# 兜底：watchdog.sh 是沙盒侧启动行的真实来源，静态解析一次
if [ -z "$PANEL_PORT" ] && [ -f /root/watchdog.sh ]; then
  PANEL_PORT="$(sed -n 's/.*LIGHTPANEL_PORT=\([0-9][0-9]*\).*/\1/p' /root/watchdog.sh | head -1)"
fi
PANEL_PORT="${PANEL_PORT:-${LIGHTPANEL_PORT:-31956}}"
echo "面板端口：$PANEL_PORT"
[ -n "$PANEL_QUOTA" ] && echo "磁盘配额：${PANEL_QUOTA} MiB"
[ -n "$PANEL_MEM" ] && echo "内存限额：${PANEL_MEM} MiB"
[ -n "$PANEL_CPU" ] && echo "CPU 配额：${PANEL_CPU} 核"

start_panel() {
  (
    if [ -n "$PANEL_HOST" ]; then export LIGHTPANEL_HOST="$PANEL_HOST"; fi
    if [ -n "$PANEL_DATA" ]; then export LIGHTPANEL_DATA_DIR="$PANEL_DATA"; fi
    if [ -n "$PANEL_QUOTA" ]; then export LIGHTPANEL_DISK_QUOTA_MB="$PANEL_QUOTA"; fi
    if [ -n "$PANEL_MEM" ]; then export LIGHTPANEL_MEM_LIMIT_MB="$PANEL_MEM"; fi
    if [ -n "$PANEL_CPU" ]; then export LIGHTPANEL_CPU_CORES="$PANEL_CPU"; fi
    if [ -n "$PANEL_SECRET" ]; then export LIGHTPANEL_SECRET_KEY="$PANEL_SECRET"; fi
    export LIGHTPANEL_PORT="$PANEL_PORT"
    cd "$DIR" && setsid nohup ./lightpanel >>/root/lp_run.log 2>&1 </dev/null &
  )
}

if [ -n "$OLDPIDS" ]; then
  echo "停面板 pid=$OLDPIDS"
  for p in $OLDPIDS; do kill "$p" 2>/dev/null || true; done
  sleep 2
  for p in $(find_panel_pids); do kill -9 "$p" 2>/dev/null || true; done
fi

# 6) 原子替换
cp -a "$NEW" "$DIR/lightpanel.new"
mv -f "$DIR/lightpanel.new" "$DIR/lightpanel"

# 7) 启动并探活
# 判定标准改为 /health 返回本次版本号，而不是「进程是否存在」：
# ① 旧进程释放端口有延迟，新进程可能先失败一次再由 watchdog 拉起；
# ② 进程在但版本没换（mv 未生效）同样是失败，只看 PID 会漏判。
start_panel
HEALTH=""
for _ in $(seq 1 30); do
  sleep 1
  HEALTH="$(curl -s --max-time 2 "http://127.0.0.1:$PANEL_PORT/health" 2>/dev/null || true)"
  case "$HEALTH" in
    *"\"version\":\"$VERSION_WANT\""*) break ;;
  esac
  HEALTH=""
done
if [ -z "$HEALTH" ]; then
  echo "启动失败：30 秒内 /health 未返回 $VERSION_WANT（最后响应：无）"
  echo "排查：tail -20 /root/lp_run.log"
  exit 1
fi
NEWPID="$(find_panel_pids | awk '{print $1}')"
echo "新面板 pid=${NEWPID:-未知}，/health 版本校验通过：$VERSION_WANT"

trap - ERR
echo "=== 部署成功（备份 /root/lightpanel.bak-$TS）==="
REMOTE
