#!/bin/sh
set -eu
export LC_ALL=C

fail() {
    printf '%s\n' "$1" >&2
    exit 1
}

username=${EDUGRADE_REDIS_USERNAME:-}
password=${EDUGRADE_REDIS_PASSWORD:-}
password_file=${EDUGRADE_REDIS_PASSWORD_FILE:-}
if [ -n "$password_file" ]; then
    [ -z "$password" ] || fail 'Set only one of EDUGRADE_REDIS_PASSWORD and EDUGRADE_REDIS_PASSWORD_FILE'
    [ -f "$password_file" ] || fail 'Cannot read EDUGRADE_REDIS_PASSWORD_FILE'
    bytes="$(wc -c 2>/dev/null < "$password_file")" || fail 'Cannot read EDUGRADE_REDIS_PASSWORD_FILE'
    error='EDUGRADE_REDIS_PASSWORD_FILE must contain one non-empty credential of at most 8192 bytes'
    [ "$bytes" -le 8192 ] || fail "$error"
    # Shell 变量不能保存 NUL，先比较原始字节数，避免启动和 Go 客户端使用不同口令。
    non_nul_bytes="$(tr -d '\000' 2>/dev/null < "$password_file" | wc -c)"
    [ "$non_nul_bytes" -eq "$bytes" ] || fail "$error"
    password="$(head -c 8193 "$password_file" 2>/dev/null)" || fail 'Cannot read EDUGRADE_REDIS_PASSWORD_FILE'
    # 末尾的换行与 Go 文件读取规则一致，口令中的空格保留。
    cr="$(printf '\r')"
    lf='
'
    while :; do
        case "$password" in
            *"$cr") password=${password%"$cr"} ;;
            *"$lf") password=${password%"$lf"} ;;
            *) break ;;
        esac
    done
    bom="$(printf '\357\273\277')"
    case "$password" in
        *[[:cntrl:]]*|*"$bom"*) fail "$error" ;;
        *[![:space:]]*) ;;
        *) fail "$error" ;;
    esac
fi

if [ -z "$username" ] || [ -z "$password" ]; then
    fail 'Redis ACL username and password are required; refusing to start unauthenticated'
fi
case "$username" in
    # 同名 ACL 行会重新开启 Redis 的默认用户。
    default) fail 'EDUGRADE_REDIS_USERNAME must name a dedicated ACL user' ;;
    *[!A-Za-z0-9._-]*) fail 'Redis ACL username contains unsupported characters' ;;
esac

# 与网关的 TrimSpace 和 ParseBool 一致。C locale 下的正则按 UTF-8 字节匹配 Unicode 空白。
tls_enabled="$(awk '
    BEGIN {
        space = "([[:space:]]|\302[\205\240]|\341\232\200|\342\200[\200-\212\250\251\257]|\342\201\237|\343\200\200)+"
        value = ENVIRON["EDUGRADE_REDIS_TLS_ENABLED"]
        sub("^" space, "", value)
        sub(space "$", "", value)
        print value
    }
')"
case "$tls_enabled" in
    1|t|T|true|True|TRUE) tls_enabled=true ;;
    ''|0|f|F|false|False|FALSE) tls_enabled=false ;;
    *) fail 'EDUGRADE_REDIS_TLS_ENABLED must be a valid boolean' ;;
esac

case "${1:-}" in
    serve)
        # 默认用户始终关闭，文件里只保存应用用户的密码哈希。
        umask 077
        acl_file="${TMPDIR:-/tmp}/users.acl"
        password_hash="$(printf '%s' "$password" | sha256sum | cut -d ' ' -f 1)"
        printf 'user default off\nuser %s on #%s ~* +@all -@admin -@dangerous\n' \
            "$username" "$password_hash" > "$acl_file"
        # 评分副本只能读写自己的回执。加密密钥只挂载给评分进程，不交给 Redis。
        receipt_file=${EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD_FILE:-}
        if [ -n "$receipt_file" ]; then
            [ "$tls_enabled" = true ] || fail 'Grading receipts require Redis TLS'
            [ "$username" != edugrade-grading ] || fail 'Redis application and grading users must differ'
            [ -f "$receipt_file" ] && [ "$(wc -c < "$receipt_file")" -le 66 ] || fail 'Invalid grading Redis secret file'
            [ "$(tr -d '\000' < "$receipt_file" | wc -c)" -eq "$(wc -c < "$receipt_file")" ] || fail 'Invalid grading Redis credential'
            receipt_password="$(cat "$receipt_file")"
            receipt_password=${receipt_password%"$(printf '\r')"}
            case "$receipt_password" in *[!0-9a-fA-F]*) fail 'Invalid grading Redis credential' ;; esac
            [ "${#receipt_password}" -eq 64 ] && [ "$password" != "$receipt_password" ] || fail 'A distinct grading Redis credential is required'
            receipt_hash="$(printf '%s' "$receipt_password" | sha256sum | cut -d ' ' -f 1)"
            printf 'user edugrade-grading on #%s ~edugrade:grading:receipt:* +ping +get +set +del +eval\n' "$receipt_hash" >> "$acl_file"
        fi
        chmod 600 "$acl_file"
        set -- redis-server --appendonly yes --aclfile "$acl_file"
        if [ "$tls_enabled" = true ]; then
            set -- "$@" --port 0 --tls-port 6379 \
                --tls-cert-file /run/secrets/redis/server.crt \
                --tls-key-file /run/secrets/redis/server.key \
                --tls-ca-cert-file /run/secrets/redis/ca.crt \
                --tls-auth-clients no
        fi
        exec "$@"
        ;;
    health)
        set -- --user "$username"
        if [ "$tls_enabled" = true ]; then
            set -- "$@" --tls --cacert /run/secrets/redis/ca.crt \
                --sni "${EDUGRADE_REDIS_TLS_SERVER_NAME:-redis}" -h redis
        fi
        # 探针使用同一应用 ACL 用户，口令只传给 redis-cli 的环境。
        reply="$(REDISCLI_AUTH="$password" redis-cli "$@" ping 2>/dev/null)"
        [ "$reply" = PONG ]
        ;;
    *) fail 'Usage: redis-runtime.sh serve|health' ;;
esac
