#!/usr/bin/env bash
set -euo pipefail

DEFAULT_BIN="${PIGEON_BIN:-$HOME/.pigeon/bin/pigeond}"
DEFAULT_SOCKET="${PIGEON_SOCKET:-$HOME/.pigeon/pigeond.sock}"
DEFAULT_IDENTITY="${PIGEON_CODESIGN_IDENTITY:-}"
DEFAULT_IDENTIFIER="${PIGEON_CODESIGN_IDENTIFIER:-}"

usage() {
  cat <<'EOF'
pigeon-build-reload — 构建 pigeond、稳定签名并原子替换后优雅热更

用法：
  pigeon-build-reload [选项]

选项：
  --bin <路径>         目标 pigeond 路径
                       （默认 $PIGEON_BIN 或 $HOME/.pigeon/bin/pigeond）
  --socket <路径>      本机 UDS socket 路径
                       （默认 $PIGEON_SOCKET 或 $HOME/.pigeon/pigeond.sock）
  --identity <id>      签名证书
                       （默认 $PIGEON_CODESIGN_IDENTITY；未指定时自动选择
                       本机第一张有效 Apple Development 证书的 SHA-1）
  --identifier <id>    稳定签名 Identifier
                       （默认 $PIGEON_CODESIGN_IDENTIFIER；未指定时读取
                       $HOME/Library/LaunchAgents/*pigeond*.plist 的 Label，
                       读不到则回退 local.pigeon.pigeond）
  --no-reload          替换后不执行 admin reload
  --allow-adhoc        找不到 Apple Development 证书时允许回退 adhoc 签名（-）
  -h, --help           显示本帮助

说明：
  - 在仓库根目录构建 ./cmd/pigeond，临时二进制与目标同目录，
    签名并严格校验后原子 mv 替换。
  - 默认通过目标二进制执行 "pigeond admin reload --socket <socket>"，
    走优雅热更，不在子进程中直接重启服务。
  - 摘要只输出 Identifier 与签名类型，不打印证书哈希、邮箱或用户名。
EOF
}

die() {
  echo "pigeon-build-reload: $1" >&2
  exit "${2:-1}"
}

target_bin="$DEFAULT_BIN"
socket="$DEFAULT_SOCKET"
identity="$DEFAULT_IDENTITY"
identifier="$DEFAULT_IDENTIFIER"
allow_adhoc=0
do_reload=1

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      usage
      exit 0
      ;;
    --no-reload)
      do_reload=0
      shift
      ;;
    --allow-adhoc)
      allow_adhoc=1
      shift
      ;;
    --bin)
      if [[ $# -lt 2 ]]; then
        die "--bin 需要路径" 2
      fi
      target_bin="$2"
      shift 2
      ;;
    --bin=*)
      target_bin="${1#--bin=}"
      shift
      ;;
    --socket)
      if [[ $# -lt 2 ]]; then
        die "--socket 需要路径" 2
      fi
      socket="$2"
      shift 2
      ;;
    --socket=*)
      socket="${1#--socket=}"
      shift
      ;;
    --identity)
      if [[ $# -lt 2 ]]; then
        die "--identity 需要签名证书标识" 2
      fi
      identity="$2"
      shift 2
      ;;
    --identity=*)
      identity="${1#--identity=}"
      shift
      ;;
    --identifier)
      if [[ $# -lt 2 ]]; then
        die "--identifier 需要签名 Identifier" 2
      fi
      identifier="$2"
      shift 2
      ;;
    --identifier=*)
      identifier="${1#--identifier=}"
      shift
      ;;
    --)
      shift
      if [[ $# -gt 0 ]]; then
        die "不接受位置参数：$1" 2
      fi
      ;;
    -*)
      die "未知选项 $1（运行 --help 查看用法）" 2
      ;;
    *)
      die "不接受位置参数：$1（运行 --help 查看用法）" 2
      ;;
  esac
done

if [[ -z "$target_bin" ]]; then
  die "--bin 路径不能为空" 2
fi
if [[ -z "$socket" ]]; then
  die "--socket 路径不能为空" 2
fi

caller_pwd="$PWD"
case "$target_bin" in
  /*) ;;
  *) target_bin="$caller_pwd/$target_bin" ;;
esac
case "$socket" in
  /*) ;;
  *) socket="$caller_pwd/$socket" ;;
esac

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd -- "$script_dir/.." && pwd)"

if ! command -v go >/dev/null 2>&1; then
  die "找不到 go 命令，无法构建 pigeond" 1
fi

resolve_identity() {
  local output=""
  output="$(security find-identity -v -p codesigning 2>/dev/null || true)"
  printf '%s\n' "$output" | awk '
    /Apple Development:/ {
      for (i = 1; i <= NF; i++) {
        if (length($i) == 40 && $i ~ /^[0-9A-Fa-f]+$/) {
          print $i
          exit
        }
      }
    }
  '
}

if [[ -z "$identity" ]]; then
  if ! command -v security >/dev/null 2>&1; then
    if [[ "$allow_adhoc" -eq 1 ]]; then
      identity="-"
    else
      die "找不到 security 命令，无法定位 Apple Development 证书；可显式传 --identity 或 --allow-adhoc" 1
    fi
  else
    identity="$(resolve_identity)"
    if [[ -z "$identity" ]]; then
      if [[ "$allow_adhoc" -eq 1 ]]; then
        identity="-"
      else
        die "未找到有效的 Apple Development 签名证书；请安装证书、显式传 --identity，或传 --allow-adhoc 回退 adhoc" 1
      fi
    fi
  fi
fi

resolve_identifier() {
  local plist label
  for plist in "$HOME/Library/LaunchAgents"/*pigeond*.plist; do
    [[ -e "$plist" ]] || continue
    [[ -x /usr/libexec/PlistBuddy ]] || break
    label="$(/usr/libexec/PlistBuddy -c 'Print :Label' "$plist" 2>/dev/null || true)"
    label="$(printf '%s' "$label" | tr -d '\r\n' | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
    if [[ -n "$label" ]]; then
      printf '%s\n' "$label"
      return 0
    fi
  done
  printf '%s\n' "local.pigeon.pigeond"
}

if [[ -z "$identifier" ]]; then
  identifier="$(resolve_identifier)"
fi

if ! command -v codesign >/dev/null 2>&1; then
  die "找不到 codesign 命令，无法签名" 1
fi

target_dir="$(dirname "$target_bin")"
mkdir -p "$target_dir"
tmp_bin="$(mktemp "${target_dir}/.pigeond.build.XXXXXX")"
cleanup() {
  if [[ -n "${tmp_bin:-}" && -e "$tmp_bin" ]]; then
    rm -f "$tmp_bin"
  fi
}
trap cleanup EXIT

(cd "$repo_root" && go build -o "$tmp_bin" ./cmd/pigeond)
codesign --force --sign "$identity" --identifier "$identifier" "$tmp_bin"
codesign --verify --strict "$tmp_bin"
chmod 755 "$tmp_bin"
mv -f "$tmp_bin" "$target_bin"
tmp_bin=""

codesign_info="$(codesign -dvv "$target_bin" 2>&1 || true)"
summary="$(printf '%s\n' "$codesign_info" | awk -F= '
  /^Identifier=/ { if (id == "") id = substr($0, index($0, "=") + 1) }
  /^Authority=Apple Development:/ { dev = 1 }
  /^Authority=Developer ID Application:/ { devid = 1 }
  END {
    if (dev) type = "Apple Development"
    else if (devid) type = "Developer ID Application"
    else type = "certificate"
    print id "\t" type
  }
')"
actual_identifier=""
signature_type=""
IFS=$'\t' read -r actual_identifier signature_type <<< "$summary" || true
if [[ "$identity" == "-" ]]; then
  signature_type="adhoc"
fi
if [[ -z "${actual_identifier:-}" ]]; then
  actual_identifier="$identifier"
fi
printf '签名摘要: Identifier=%s SignatureType=%s\n' "$actual_identifier" "$signature_type"

if [[ "$do_reload" -eq 1 ]]; then
  "$target_bin" admin reload --socket "$socket"
fi
