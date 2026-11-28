#!/bin/sh
# Initialize through the existing loopback-only endpoint, including bridge mode.
set -eu
interactive=1
if [ "${1:-}" = --stdin ]; then
    interactive=0
    shift
fi
port=${1:-11984}
case "$port" in ''|*[!0-9]*) echo '端口必须为数字。' >&2; exit 1 ;; esac
if [ "$#" -gt 1 ] || [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
    echo '用法：jianjia-init [--stdin] [API端口]' >&2
    exit 1
fi
base="http://127.0.0.1:$port/api/platform/auth"
if ! curl --noproxy '*' --fail --silent --show-error "$base/status" | jq -e '.initialized == false and .can_setup == true' >/dev/null; then
    echo '服务未就绪或已创建管理员；此工具不会重置已有账号。' >&2
    exit 1
fi
if [ "$interactive" -eq 1 ]; then
    if [ ! -t 0 ]; then
        echo '请使用 docker exec -it 交互输入，或通过 --stdin 输入三行：用户名、显示名称、密码。' >&2
        exit 1
    fi
    printf '用户名：'
fi
IFS= read -r username
if [ "$interactive" -eq 1 ]; then printf '显示名称（留空使用用户名）：'; fi
IFS= read -r display
display=${display:-$username}
if [ "$interactive" -eq 1 ]; then
    tty_state=$(stty -g)
    trap 'stty "$tty_state" 2>/dev/null || true' EXIT
    trap 'exit 130' HUP INT TERM
    printf '密码（至少 8 字节）：'
    stty -echo
fi
IFS= read -r password
if [ "$interactive" -eq 1 ]; then
    printf '\n再次输入密码：'
    IFS= read -r confirmation
    stty "$tty_state"
    printf '\n'
    if [ "$password" != "$confirmation" ]; then
        echo '两次密码不一致，未创建账号。' >&2
        exit 1
    fi
fi
# Secrets travel over stdin, never through process arguments or environment.
printf '%s\n%s\n%s\n' "$username" "$display" "$password" \
    | jq -Rn '[inputs] | {username:.[0],display:.[1],password:.[2],enabled:true}' \
    | curl --noproxy '*' --fail-with-body --silent --show-error \
        -H 'Content-Type: application/json' --data-binary @- "$base/setup" \
    | jq -e -r -s 'if length == 1 and .[0].role == "admin" then "管理员已创建：" + .[0].username else error(.[0].error // "创建失败，服务未返回管理员信息") end'
unset password confirmation
