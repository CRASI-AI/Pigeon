#!/usr/bin/env bash
set -euo pipefail

DEFAULT_PLATFORM="ios"
DEFAULT_TTL="180"
DEFAULT_SOCKET="${PIGEON_SOCKET:-$HOME/.pigeon/pigeond.sock}"

usage() {
  cat <<'EOF'
pigeon-pair — 在本机签发一次性配对码并管理已配对设备

用法：
  pigeon-pair [设备名] [ios|macos] [ttl]
  pigeon-pair --name <名称> [--platform ios|macos] [--ttl <1..180>] [--no-copy]
  pigeon-pair --list
  pigeon-pair --revoke <device-id>
  pigeon-pair --delete <device-id>
  pigeon-pair --prune-revoked
  pigeon-pair -h | --help

说明：
  - 无参数时直接签发 180 秒有效的 ios 一次性配对码。
  - 配对码只在本机生成并显示；默认在 macOS 上通过 pbcopy 只复制配对码本体，
    不写入磁盘文件或日志。可用 --no-copy 关闭自动复制。
  - 仅通过本机 pigeond admin 与私有 UDS 操作，不开放任何远程 HTTP 路由。
  - --delete 仅删除已撤销设备；--prune-revoked 仅清空已撤销记录，保留活跃设备与历史。
  - 二进制查找顺序：$PIGEON_ADMIN_BIN -> $HOME/.pigeon/bin/pigeond -> PATH 中的 pigeond。
  - socket 默认：${PIGEON_SOCKET:-$HOME/.pigeon/pigeond.sock}。

选项：
  --name <名称>        设备名（可选）
  --platform <平台>    ios 或 macos（默认 ios）
  --ttl <秒>           有效期 1..180（默认 180）
  --socket <路径>      本机 pigeond socket 路径
  --bin <路径>         pigeond 二进制路径
  --no-copy            不自动复制配对码到剪贴板
  --list               列出已配对设备
  --revoke <device-id> 撤销指定设备
  --delete <device-id> 删除一条已撤销设备记录（活跃设备会被拒绝）
  --prune-revoked      清空全部已撤销设备记录（保留活跃设备与历史）
  -h, --help           显示本帮助
EOF
}

resolve_bin() {
  if [[ -n "${bin_override:-}" ]]; then
    if [[ -x "$bin_override" ]]; then
      printf '%s\n' "$bin_override"
      return 0
    fi
    echo "pigeon-pair: --bin 指定的 pigeond 不存在或不可执行：$bin_override" >&2
    return 1
  fi
  if [[ -n "${PIGEON_ADMIN_BIN:-}" ]]; then
    if [[ -x "$PIGEON_ADMIN_BIN" ]]; then
      printf '%s\n' "$PIGEON_ADMIN_BIN"
      return 0
    fi
    echo "pigeon-pair: PIGEON_ADMIN_BIN 指定的 pigeond 不存在或不可执行：$PIGEON_ADMIN_BIN" >&2
    return 1
  fi
  if [[ -x "$HOME/.pigeon/bin/pigeond" ]]; then
    printf '%s\n' "$HOME/.pigeon/bin/pigeond"
    return 0
  fi
  if command -v pigeond >/dev/null 2>&1; then
    command -v pigeond
    return 0
  fi
  echo "pigeon-pair: 找不到 pigeond（可设置 PIGEON_ADMIN_BIN 或使用 --bin）" >&2
  return 1
}

detect_serve_url() {
  if ! command -v tailscale >/dev/null 2>&1; then
    return 0
  fi
  tailscale serve status 2>/dev/null | awk '
    match($0, /https:\/\/[A-Za-z0-9.-]+\.ts\.net/) {
      print substr($0, RSTART, RLENGTH)
      exit
    }
  ' || true
}

validate_ttl() {
  local raw="$1"
  case "$raw" in
    ""|*[!0-9]*)
      echo "pigeon-pair: 有效期必须是 1 到 180 的整数（收到：$raw）" >&2
      exit 2
      ;;
  esac
  if [[ "${#raw}" -gt 4 ]]; then
    echo "pigeon-pair: 有效期必须是 1 到 180 的整数（收到：$raw）" >&2
    exit 2
  fi
  local value=$((10#$raw))
  if (( value < 1 || value > 180 )); then
    echo "pigeon-pair: 有效期必须是 1 到 180 的整数（收到：$raw）" >&2
    exit 2
  fi
  printf '%s\n' "$value"
}

name=""
name_set=0
platform=""
platform_set=0
ttl=""
ttl_set=0
socket="$DEFAULT_SOCKET"
bin_override=""
no_copy=0
mode="pair"
revoke_id=""
delete_id=""
positionals=()

select_mode() {
  local next_mode="$1"
  local next_flag="$2"
  if [[ "$mode" != "pair" && "$mode" != "$next_mode" ]]; then
    echo "pigeon-pair: $next_flag 不能与其他操作模式同时使用" >&2
    exit 2
  fi
  mode="$next_mode"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      usage
      exit 0
      ;;
    --no-copy)
      no_copy=1
      shift
      ;;
    --list)
      select_mode list --list
      shift
      ;;
    --revoke)
      if [[ $# -lt 2 ]]; then
        echo "pigeon-pair: --revoke 需要设备 ID" >&2
        exit 2
      fi
      select_mode revoke --revoke
      revoke_id="$2"
      shift 2
      ;;
    --revoke=*)
      select_mode revoke --revoke
      revoke_id="${1#--revoke=}"
      shift
      ;;
    --delete)
      if [[ $# -lt 2 ]]; then
        echo "pigeon-pair: --delete 需要设备 ID" >&2
        exit 2
      fi
      select_mode delete --delete
      delete_id="$2"
      shift 2
      ;;
    --delete=*)
      select_mode delete --delete
      delete_id="${1#--delete=}"
      shift
      ;;
    --prune-revoked)
      select_mode prune --prune-revoked
      shift
      ;;
    --name)
      if [[ $# -lt 2 ]]; then
        echo "pigeon-pair: --name 需要设备名" >&2
        exit 2
      fi
      name="$2"
      name_set=1
      shift 2
      ;;
    --name=*)
      name="${1#--name=}"
      name_set=1
      shift
      ;;
    --platform)
      if [[ $# -lt 2 ]]; then
        echo "pigeon-pair: --platform 需要 ios 或 macos" >&2
        exit 2
      fi
      platform="$2"
      platform_set=1
      shift 2
      ;;
    --platform=*)
      platform="${1#--platform=}"
      platform_set=1
      shift
      ;;
    --ttl)
      if [[ $# -lt 2 ]]; then
        echo "pigeon-pair: --ttl 需要 1..180 的整数" >&2
        exit 2
      fi
      ttl="$2"
      ttl_set=1
      shift 2
      ;;
    --ttl=*)
      ttl="${1#--ttl=}"
      ttl_set=1
      shift
      ;;
    --socket)
      if [[ $# -lt 2 ]]; then
        echo "pigeon-pair: --socket 需要路径" >&2
        exit 2
      fi
      socket="$2"
      shift 2
      ;;
    --socket=*)
      socket="${1#--socket=}"
      shift
      ;;
    --bin)
      if [[ $# -lt 2 ]]; then
        echo "pigeon-pair: --bin 需要路径" >&2
        exit 2
      fi
      bin_override="$2"
      shift 2
      ;;
    --bin=*)
      bin_override="${1#--bin=}"
      shift
      ;;
    --)
      shift
      while [[ $# -gt 0 ]]; do
        positionals+=("$1")
        shift
      done
      ;;
    -*)
      echo "pigeon-pair: 未知选项 $1" >&2
      echo "运行 pigeon-pair --help 查看用法" >&2
      exit 2
      ;;
    *)
      positionals+=("$1")
      shift
      ;;
  esac
done

if [[ "$mode" != "pair" && ${#positionals[@]} -gt 0 ]]; then
  echo "pigeon-pair: $mode 模式不接受位置参数" >&2
  exit 2
fi

if [[ "$mode" == "pair" ]]; then
  if [[ ${#positionals[@]} -gt 3 ]]; then
    echo "pigeon-pair: 位置参数过多，用法：pigeon-pair [设备名] [ios|macos] [ttl]" >&2
    exit 2
  fi
  if [[ ${#positionals[@]} -ge 1 && -n "${positionals[0]}" ]]; then
    if [[ $name_set -eq 1 ]]; then
      echo "pigeon-pair: 设备名请只指定一次" >&2
      exit 2
    fi
    name="${positionals[0]}"
  fi
  if [[ ${#positionals[@]} -ge 2 ]]; then
    if [[ $platform_set -eq 1 ]]; then
      echo "pigeon-pair: 平台请只指定一次" >&2
      exit 2
    fi
    platform="${positionals[1]}"
    platform_set=1
  fi
  if [[ ${#positionals[@]} -ge 3 ]]; then
    if [[ $ttl_set -eq 1 ]]; then
      echo "pigeon-pair: 有效期请只指定一次" >&2
      exit 2
    fi
    ttl="${positionals[2]}"
    ttl_set=1
  fi
fi

if [[ $platform_set -eq 0 ]]; then
  platform="$DEFAULT_PLATFORM"
fi
platform="$(printf '%s' "$platform" | tr '[:upper:]' '[:lower:]')"
case "$platform" in
  ios|macos) ;;
  *)
    echo "pigeon-pair: 平台仅支持 ios 或 macos（收到：$platform）" >&2
    exit 2
    ;;
esac

if [[ $ttl_set -eq 0 ]]; then
  ttl="$DEFAULT_TTL"
fi
ttl="$(validate_ttl "$ttl")"

if [[ -z "$socket" ]]; then
  echo "pigeon-pair: socket 路径不能为空" >&2
  exit 2
fi

if [[ "$mode" == "revoke" && -z "$revoke_id" ]]; then
  echo "pigeon-pair: --revoke 需要非空设备 ID" >&2
  exit 2
fi

if [[ "$mode" == "delete" && -z "$delete_id" ]]; then
  echo "pigeon-pair: --delete 需要非空设备 ID" >&2
  exit 2
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "pigeon-pair: 需要 python3 解析本机管理返回的 JSON" >&2
  exit 1
fi

if ! bin="$(resolve_bin)"; then
  exit 1
fi

PY_HELPER='
import datetime
import json
import subprocess
import sys
import unicodedata

mode = sys.argv[1] if len(sys.argv) > 1 else "pair"
raw = sys.stdin.read()
try:
    data = json.loads(raw)
except Exception:
    text = raw.strip()
    if text and not text.startswith("{"):
        print("pigeon-pair: " + text[:500], file=sys.stderr)
    else:
        print("pigeon-pair: 无法解析本机配对管理返回的 JSON", file=sys.stderr)
    sys.exit(1)

if not isinstance(data, dict):
    print("pigeon-pair: 本机配对管理返回了无法识别的响应", file=sys.stderr)
    sys.exit(1)

if not data.get("ok"):
    err = data.get("error") or {}
    code = str(err.get("code") or "")
    message = str(err.get("message") or "本机配对管理命令失败")
    prefix = "pigeon-pair: "
    if code:
        prefix += "[" + code + "] "
    print(prefix + message, file=sys.stderr)
    sys.exit(1)

result = data.get("result")

def format_time(value):
    if not value:
        return "—"
    text = str(value)
    try:
        normalized = text.replace("Z", "+00:00")
        parsed = datetime.datetime.fromisoformat(normalized)
        return parsed.astimezone().strftime("%Y-%m-%d %H:%M:%S")
    except Exception:
        return text

def display_width(text):
    width = 0
    for ch in text:
        width += 2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1
    return width

def pad_cell(text, width):
    return text + " " * max(0, width - display_width(text))

if mode == "pair":
    if not isinstance(result, dict):
        print("pigeon-pair: 本机配对管理返回了无法识别的响应", file=sys.stderr)
        sys.exit(1)
    code = str(result.get("code") or "")
    expires_at = str(result.get("expires_at") or "")
    fallback_ttl = sys.argv[2] if len(sys.argv) > 2 else "180"
    no_copy = len(sys.argv) > 3 and sys.argv[3] == "0"
    serve_url = sys.argv[4] if len(sys.argv) > 4 else ""
    ttl_seconds = result.get("ttl_seconds", fallback_ttl)
    if not code:
        print("pigeon-pair: 返回结果中没有配对码", file=sys.stderr)
        sys.exit(1)
    copied = False
    if not no_copy and sys.platform == "darwin":
        try:
            proc = subprocess.run(["pbcopy"], input=code.encode("utf-8"), check=False)
            copied = proc.returncode == 0
        except OSError:
            copied = False
    print("Pigeon 一次性配对码")
    if serve_url:
        print("服务端地址: " + serve_url)
    else:
        print("服务端地址: 未自动检测到，请在 Mac 终端运行 tailscale serve status 查看并填写")
    print("配对码: " + code)
    expiry_text = format_time(expires_at)
    print("有效期: " + str(ttl_seconds) + " 秒")
    remaining = None
    try:
        normalized = expires_at.replace("Z", "+00:00")
        parsed = datetime.datetime.fromisoformat(normalized)
        if parsed.tzinfo is None:
            parsed = parsed.replace(tzinfo=datetime.timezone.utc)
        remaining = max(
            0,
            int((parsed - datetime.datetime.now(datetime.timezone.utc)).total_seconds().real),
        )
    except Exception:
        remaining = None
    if remaining is None:
        remaining = ttl_seconds
    print("剩余有效期: " + str(remaining) + " 秒")
    print("过期时间: " + expiry_text)
    if copied:
        print("已复制配对码到剪贴板（加 --no-copy 可关闭）")
    elif not no_copy and sys.platform == "darwin":
        print("提示: 未能自动复制到剪贴板，请手动复制上方配对码")
    elif no_copy:
        print("提示: 已按 --no-copy 关闭自动复制")
elif mode == "list":
    if not isinstance(result, list):
        print("pigeon-pair: 本机配对管理返回了无法识别的响应", file=sys.stderr)
        sys.exit(1)
    if not result:
        print("暂无已配对设备")
        sys.exit(0)
    headers = ["设备 ID", "名称", "平台", "状态", "最后在线"]
    rows = []
    for device in result:
        if not isinstance(device, dict):
            continue
        rows.append([
            str(device.get("id") or ""),
            str(device.get("name") or "") or "—",
            str(device.get("platform") or "") or "—",
            "活跃" if device.get("active") else "已撤销",
            format_time(device.get("last_seen_at")),
        ])
    widths = [display_width(h) for h in headers]
    for row in rows:
        for index, cell in enumerate(row):
            widths[index] = max(widths[index], display_width(cell))
    print("  ".join(pad_cell(h, widths[index]) for index, h in enumerate(headers)))
    print("  ".join("-" * max(1, widths[index]) for index in range(len(headers))))
    for row in rows:
        print("  ".join(pad_cell(cell, widths[index]) for index, cell in enumerate(row)))
elif mode == "revoke":
    if not isinstance(result, dict):
        print("pigeon-pair: 本机配对管理返回了无法识别的响应", file=sys.stderr)
        sys.exit(1)
    device_id = str(result.get("id") or "")
    device_name = str(result.get("name") or "") or device_id
    if device_id:
        print("已撤销设备: " + device_name + "（" + device_id + "）")
    else:
        print("设备已撤销")
elif mode == "delete":
    if not isinstance(result, dict):
        print("pigeon-pair: 本机配对管理返回了无法识别的响应", file=sys.stderr)
        sys.exit(1)
    device_id = str(result.get("id") or "")
    if not result.get("deleted") or not device_id:
        print("pigeon-pair: 返回结果未确认设备已删除", file=sys.stderr)
        sys.exit(1)
    print("已删除已撤销设备：" + device_id)
elif mode == "prune":
    if not isinstance(result, dict):
        print("pigeon-pair: 本机配对管理返回了无法识别的响应", file=sys.stderr)
        sys.exit(1)
    try:
        deleted_count = int(result.get("deleted"))
    except Exception:
        print("pigeon-pair: 返回结果中没有有效的删除数量", file=sys.stderr)
        sys.exit(1)
    if deleted_count < 0:
        print("pigeon-pair: 返回结果中没有有效的删除数量", file=sys.stderr)
        sys.exit(1)
    print("已清空已撤销记录：" + str(deleted_count) + " 条")
else:
    print("pigeon-pair: 未知输出模式", file=sys.stderr)
    sys.exit(1)
'

case "$mode" in
  pair)
    args=(admin pair --socket "$socket" --ttl-seconds "$ttl" --platform "$platform")
    if [[ -n "$name" ]]; then
      args+=(--name "$name")
    fi
    serve_url="$(detect_serve_url || true)"
    copy_flag=1
    if [[ "$no_copy" -eq 1 ]]; then
      copy_flag=0
    fi
    "$bin" "${args[@]}" 2>&1 | python3 -c "$PY_HELPER" pair "$ttl" "$copy_flag" "$serve_url"
    ;;
  list)
    "$bin" admin devices --socket "$socket" 2>&1 | python3 -c "$PY_HELPER" list
    ;;
  revoke)
    "$bin" admin revoke-device --socket "$socket" --device-id "$revoke_id" 2>&1 \
      | python3 -c "$PY_HELPER" revoke
    ;;
  delete)
    "$bin" admin delete-device --socket "$socket" --device-id "$delete_id" 2>&1 \
      | python3 -c "$PY_HELPER" delete
    ;;
  prune)
    "$bin" admin prune-revoked-devices --socket "$socket" 2>&1 \
      | python3 -c "$PY_HELPER" prune
    ;;
esac
