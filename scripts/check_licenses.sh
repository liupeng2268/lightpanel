#!/usr/bin/env bash
# 依赖许可证扫描（对应 docs/项目规范.md D5）
#
# 用途：把 docs/依赖许可证清单.md 的结论变成可复算的事实，防止清单随
#       go.mod 变更而腐化。只读，不修改任何文件，不联网（需模块已在本地缓存）。
#
# 用法：bash scripts/check_licenses.sh [目标平台…]
#       默认 targets = linux/amd64 linux/arm64 windows/amd64 darwin/arm64
#
# 判定：对每个目标平台求「实际参与编译的第三方模块」，再逐个读模块目录里的
#       LICENSE/COPYING 首段判定类型。区分「随产物分发」与「仅编译期存在」——
#       前者才有许可证相容性义务，后者没有。
set -u

cd "$(dirname "$0")/.." || exit 1

export GOFLAGS="${GOFLAGS:-}"
if ! command -v go >/dev/null 2>&1; then
  echo "需要 go 工具链（可 export PATH=<repo>/../tools/go/bin:\$PATH）" >&2
  exit 1
fi

TARGETS=("$@")
[ ${#TARGETS[@]} -eq 0 ] && TARGETS=(linux/amd64 linux/arm64 windows/amd64 darwin/arm64)

# 全部模块路径 → 磁盘目录（含未被引用的间接依赖，用于检查 go.mod 全量）
mapfile -t MODLINE < <(go list -m -f '{{.Path}}	{{.Dir}}' all 2>/dev/null)

# go list -deps 给的是包路径（如 github.com/shirou/gopsutil/v3/cpu），
# go list -m 给的是模块路径（github.com/shirou/gopsutil/v3）。两者需按最长前缀归一，
# 否则子包会被误判成「模块目录缺失」。
resolve_mod() {
  local pkg="$1" line p d best="" bestlen=-1
  for line in "${MODLINE[@]}"; do
    p="${line%%	*}"; d="${line#*	}"
    case "$pkg" in
      "$p"|"$p"/*)
        if [ ${#p} -gt $bestlen ]; then best="$p"; bestlen=${#p}; fi
        ;;
    esac
  done
  [ -n "$best" ] && printf '%s' "$best"
}

dir_of() {
  local mod="$1" line p d
  for line in "${MODLINE[@]}"; do
    p="${line%%	*}"; d="${line#*	}"
    [ "$p" = "$mod" ] && { printf '%s' "$d"; return 0; }
  done
  return 1
}

license_kind() {
  local dir="$1" txt="" f t
  for f in "$dir"/LICEN[SC]E "$dir"/LICEN[SC]E.* "$dir"/COPYING "$dir"/COPYING.*; do
    [ -f "$f" ] || continue
    txt="$txt$(cat "$f" 2>/dev/null)"
  done
  [ -z "$txt" ] && { printf 'NO_LICENSE'; return; }
  t="$(printf '%s' "$txt" | tr 'A-Z' 'a-z')"
  case "$t" in
    *"apache license"*)                 printf 'Apache-2.0' ;;
    *"mozilla public license"*)         printf 'MPL-2.0' ;;
    *"gnu lesser general public"*)      printf 'LGPL' ;;
    *"gnu general public"*)             printf 'GPL' ;;
    *"permission is hereby granted, free of charge"*|*"mit license"*) printf 'MIT' ;;
    *"permission to use, copy, modify, and/or distribute"*) printf 'ISC' ;;
    *"neither the name"*)               printf 'BSD-3-Clause' ;;
    *"redistribution and use in source and binary forms"*) printf 'BSD-2-Clause' ;;
    *)                                  printf 'OTHER' ;;
  esac
}

echo "== 随产物分发的第三方模块（按目标平台） =="
printf '%-18s %s\n' "TARGET" "MODULES"
declare -A SEEN
for t in "${TARGETS[@]}"; do
  os="${t%%/*}"; arch="${t##*/}"
  pkgs="$(CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go list -deps . 2>/dev/null \
    | grep -E '^(github\.com|golang\.org|gopkg\.in|go\.uber\.org)')"
  mods=""
  for pkg in $pkgs; do
    m="$(resolve_mod "$pkg")"
    [ -n "$m" ] && mods="$mods$m"$'\n'
  done
  mods="$(printf '%s' "$mods" | sort -u | tr '\n' ' ')"
  printf '%-18s %s\n' "$t" "${mods:-（无）}"
  for m in $mods; do SEEN["$m"]=1; done
done

echo
echo "== 许可证类型（分发型模块） =="
printf '%-42s %s\n' "MODULE" "LICENSE"
BAD=0
WARN=0
for m in $(printf '%s\n' "${!SEEN[@]}" | sort); do
  d="$(dir_of "$m" || true)"
  if [ -z "${d:-}" ] || [ ! -d "$d" ]; then
    printf '%-42s %s\n' "$m" "（模块目录缺失，先 go mod download）"
    BAD=1
    continue
  fi
  k="$(license_kind "$d")"
  printf '%-42s %s\n' "$m" "$k"
  case "$k" in
    GPL|LGPL|NO_LICENSE|OTHER) BAD=1 ;;
    # MPL-2.0 是文件级弱 copyleft：以未修改的依赖形式静态链接，义务限于
    # 「保留声明 + 修改过的 MPL 文件须开源」。本项目不修改依赖源码，相容；
    # 但需登记，不能静默通过。
    MPL-2.0) WARN=1 ;;
  esac
done

echo
echo "== go.mod 全量模块（含不参与编译的） =="
printf '%-42s %-14s %s\n' "MODULE" "LICENSE" "IN_ARTIFACT"
for line in "${MODLINE[@]}"; do
  p="${line%%	*}"; d="${line#*	}"
  [ "$p" = "lightpanel" ] && continue
  if [ -n "${d:-}" ] && [ -d "$d" ]; then k="$(license_kind "$d")"; else k="(缺失)"; fi
  if [ -n "${SEEN[$p]:-}" ]; then ia="yes"; else ia="no"; fi
  printf '%-42s %-14s %s\n' "$p" "$k" "$ia"
done

echo
if [ "$BAD" -eq 0 ] && [ "$WARN" -eq 0 ]; then
  echo "结论：全部随产物分发的依赖均为宽松许可证（无 GPL/LGPL/无声明），D5 相容性检查通过。"
elif [ "$BAD" -eq 0 ]; then
  echo "结论：无可判不合规的依赖；存在需登记的弱 copyleft（MPL-2.0），义务见 docs/依赖许可证清单.md。D5 通过（附登记）。"
else
  echo "结论：存在需人工复核的依赖（GPL/LGPL/未声明/无法识别），见上方标记。" >&2
fi
echo "注意：本脚本只判类型，不判「本项目自身」的授权状态——仓库无 LICENSE 属另一议题（见规范 F6）。"
exit "$BAD"
