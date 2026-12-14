#!/usr/bin/env bash
# LightPanel CI 结论核对 —— 规范 D6 的可执行落地
# 用法: scripts/ci_status.sh                # 查当前 HEAD 的最近一次 CI
#       scripts/ci_status.sh <sha>          # 查指定提交
#       scripts/ci_status.sh --wait [秒]    # 等它跑完（默认最多等 300 秒）
#
# 为什么需要它：本地 scripts/build.sh 绿 ≠ CI 绿。两者跑在不同工具链上
# （本机 go1.25 + 本地编译的 lint，CI 是 runner 的 go + 另行安装的 lint），
# 曾出现 lint 二进制 Go 版本低于 go.mod 目标版本 → CI 连续 6 次红灯无人察觉。
#
# 退出码: 0 = 全绿  1 = 有失败  2 = 仍在运行/排队（未等到）  3 = 查不到或调用失败
set -uo pipefail

REPO="${LP_REPO:-liupeng2268/lightpanel}"
API="https://api.github.com/repos/$REPO"
WAIT_SEC=0
REF=""

while [ $# -gt 0 ]; do
  case "$1" in
    --wait)
      WAIT_SEC="${2:-300}"
      case "$WAIT_SEC" in ''|*[!0-9]*) WAIT_SEC=300 ;; esac
      shift 2 2>/dev/null || shift
      ;;
    -h|--help)
      sed -n '2,12p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) REF="$1"; shift ;;
  esac
done

[ -n "$REF" ] || REF="$(git rev-parse HEAD 2>/dev/null)"
if [ -z "$REF" ]; then
  echo "取不到提交号（不在 git 仓库里？），请显式传入 sha" >&2
  exit 3
fi

TOKEN="${GITHUB_TOKEN:-}"
if [ -z "$TOKEN" ]; then
  TOKEN="$(printf 'protocol=https\nhost=github.com\n' | git credential fill 2>/dev/null | sed -n 's/^password=//p')"
fi

api_get() {
  if [ -n "$TOKEN" ]; then
    curl -sS -H "Authorization: Bearer $TOKEN" -H "Accept: application/vnd.github+json" "$1"
  else
    curl -sS -H "Accept: application/vnd.github+json" "$1"
  fi
}

jget() { grep -o "\"$1\": \"[^\"]*\"" | head -1 | sed 's/.*: "//; s/"$//'; }

fetch_run() {
  api_get "$API/actions/runs?head_sha=$REF&per_page=1" > "$TMP/runs.json" 2>/dev/null || return 3
  grep -q '"workflow_runs"' "$TMP/runs.json" || return 3
  RUN_ID="$(grep -o '"id": [0-9]\{6,\}' "$TMP/runs.json" | head -1 | grep -o '[0-9]*')"
  STATUS="$(jget status < "$TMP/runs.json")"
  CONCLUSION="$(jget conclusion < "$TMP/runs.json")"
  URL="$(grep -o '"html_url": "[^"]*"' "$TMP/runs.json" | head -1 | sed 's/.*: "//; s/"$//')"
  return 0
}

TMP="$(mktemp -d)"
trap 'find "$TMP" -mindepth 1 -delete 2>/dev/null; rmdir "$TMP" 2>/dev/null' EXIT

DEADLINE=$(( $(date +%s) + WAIT_SEC ))
while :; do
  RUN_ID=""; STATUS=""; CONCLUSION=""; URL=""
  fetch_run || true
  if [ -n "$RUN_ID" ] && [ "$STATUS" = "completed" ]; then break; fi

  if [ "$(date +%s)" -ge "$DEADLINE" ]; then
    if [ -z "$RUN_ID" ]; then
      echo "查不到 $REF 的 CI 记录（未触发或 API 失败）" >&2
      exit 3
    fi
    echo "CI 仍在 $STATUS（已等 ${WAIT_SEC}s）：$URL"
    exit 2
  fi

  if [ -z "$RUN_ID" ]; then
    printf '  ... 尚无 CI 记录（推送后 GitHub 需几秒注册），等待中\n'
  else
    printf '  ... CI %s，等待中\n' "$STATUS"
  fi
  sleep 10
done

echo "提交   : $REF"
echo "结论   : $CONCLUSION"
echo "运行   : $URL"

if [ "$CONCLUSION" != "success" ]; then
  api_get "$API/actions/runs/$RUN_ID/jobs" > "$TMP/jobs.json" 2>/dev/null
  if [ -s "$TMP/jobs.json" ]; then
    # 步骤对象是 name 在前、conclusion 在后；job 对象相反（conclusion 在前），
    # 所以两种行形态分别匹配，不能一把抓。
    PAIRS="$(grep -oE '"name": "[^"]*"|"conclusion": "[a-z]+"' "$TMP/jobs.json" | paste - - 2>/dev/null)"
    JOBS="$(printf '%s\n' "$PAIRS" | grep -E '^"conclusion": "failure"' | sed 's/^"conclusion": "failure"[[:space:]]*"name": "//; s/"$//')"
    STEPS="$(printf '%s\n' "$PAIRS" | grep -E '^"name": "[^"]*"[[:space:]]*"conclusion": "failure"' | sed 's/^"name": "//; s/"[[:space:]]*"conclusion.*//')"
    [ -n "$JOBS" ] && printf '失败 job : %s\n' "$JOBS"
    if [ -n "$STEPS" ]; then
      printf '失败步骤:\n'
      printf '%s\n' "$STEPS" | sed 's/^/  - /'
    fi
  fi
  echo "看日志: $API/actions/runs/$RUN_ID/jobs  (取 job id 后拼 /logs)"
  exit 1
fi

exit 0
