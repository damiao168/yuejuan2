#!/usr/bin/env bash
set +x
set -euo pipefail
umask 077

cd -- "$(dirname -- "$0")/../.."
runner_temp="$(cd -- "${RUNNER_TEMP:?RUNNER_TEMP is required}" && pwd -P)"
log_file="$runner_temp/postgres-native-minio.log"
: > "$log_file"
record() {
  printf '%s\n' "$1" | tee -a "$log_file"
}

fixture_dir="$(mktemp -d "$runner_temp/postgres-native-minio.XXXXXXXX")"
# 只删除本次 mktemp 建立的目录，不让清理路径受测试输入或部署配置影响。
if [[ "${fixture_dir%/*}" != "$runner_temp" || "${fixture_dir##*/}" != postgres-native-minio.* ]]; then
  record "Invalid disposable MinIO fixture directory"
  exit 1
fi
container_name="${fixture_dir##*/}"
cleanup() {
  local result=$? cleanup_failed=0 remaining
  trap - EXIT
  # 启动失败也可能留下容器。删除时只处理本次取名的实例和匿名卷。
  if ! docker rm --force --volumes "$container_name" >/dev/null 2>&1; then
    if ! remaining="$(docker ps --all --filter "name=^/${container_name}$" --format '{{.Names}}' 2>/dev/null)" ||
      [[ -n "$remaining" ]]; then
      cleanup_failed=1
    fi
  fi
  if ! rm -rf -- "$fixture_dir"; then
    cleanup_failed=1
  fi
  if (( cleanup_failed )); then
    record "Disposable MinIO cleanup failed"
    if (( result == 0 )); then result=1; fi
  else
    record "Removed disposable MinIO container and TLS material"
  fi
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# 复用真实系统回归已固定的镜像摘要。单独拉取，便于区分注册表故障和 TLS 启动故障。
minio_image="$(sed -n 's/^[[:space:]]*image: ${EDUGRADE_MINIO_IMAGE:-\([^}]*\)}$/\1/p' infra/docker-compose/docker-compose.story060-e2e.yml)"
if [[ ! "$minio_image" =~ ^ghcr\.io/l33tlamer/minio-backup@sha256:[0-9a-f]{64}$ ]]; then
  record "Missing or invalid E2E MinIO image digest"
  exit 1
fi
for attempt in 1 2 3; do
  if docker pull "$minio_image"; then break; fi
  record "MinIO fixture image pull failed ($attempt/3)"
  if (( attempt == 3 )); then exit 1; fi
  sleep "$((attempt * 5))"
done
record "Preparing disposable loopback TLS MinIO"
mkdir -m 700 "$fixture_dir/certs"
cat > "$fixture_dir/server.ext" <<'CERT'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=IP:127.0.0.1
CERT

# 只把服务端叶证书和密钥挂载到容器。测试通过专用根证书验证回环 IP，不修改系统信任。
if ! {
  openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 1 -subj '/CN=EduGrade PostgreSQL CI CA' \
    -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign' \
    -keyout "$fixture_dir/ca.key" -out "$fixture_dir/ca.crt" &&
  openssl req -new -newkey rsa:2048 -nodes -subj '/CN=EduGrade PostgreSQL CI MinIO' \
    -keyout "$fixture_dir/certs/private.key" -out "$fixture_dir/server.csr" &&
  openssl x509 -req -sha256 -days 1 -CA "$fixture_dir/ca.crt" -CAkey "$fixture_dir/ca.key" -CAcreateserial \
    -extfile "$fixture_dir/server.ext" -in "$fixture_dir/server.csr" -out "$fixture_dir/certs/public.crt"
} >/dev/null 2>&1; then
  record "Disposable MinIO TLS certificate generation failed"
  exit 1
fi

MINIO_ROOT_USER="ci-$(openssl rand -hex 12)"
MINIO_ROOT_PASSWORD="$(openssl rand -hex 32)"
export MINIO_ROOT_USER MINIO_ROOT_PASSWORD
# 只经进程环境传递短期凭据。日志记录阶段结果，不读取容器环境或启动输出。
if [[ "${GITHUB_ACTIONS:-}" == true ]]; then
  printf '::add-mask::%s\n' "$MINIO_ROOT_USER" "$MINIO_ROOT_PASSWORD"
fi
if ! docker run --detach --rm --name "$container_name" --publish 127.0.0.1::9000 \
  --env MINIO_ROOT_USER --env MINIO_ROOT_PASSWORD --env MINIO_BROWSER=off --tmpfs /data \
  --mount "type=bind,source=$fixture_dir/certs,target=/certs,readonly" \
  "$minio_image" server --certs-dir /certs --address ':9000' /data >/dev/null 2>&1; then
  record "Disposable MinIO container could not start"
  exit 1
fi

if ! endpoint="$(docker port "$container_name" 9000/tcp 2>/dev/null)" || [[ ! "$endpoint" =~ ^127\.0\.0\.1:[0-9]+$ ]]; then
  record "Disposable MinIO did not publish a loopback endpoint"
  exit 1
fi
ready=0
for (( attempt=0; attempt<60; attempt++ )); do
  if curl --disable --noproxy 127.0.0.1 --silent --fail --cacert "$fixture_dir/ca.crt" --connect-timeout 1 --max-time 2 \
    "https://$endpoint/minio/health/ready" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
if (( !ready )); then
  record "Disposable MinIO TLS readiness did not pass"
  exit 1
fi
record "Disposable MinIO TLS readiness passed"

export EDUGRADE_TEST_MINIO_TLS_ENDPOINT="$endpoint"
export EDUGRADE_TEST_MINIO_TLS_CA_FILE="$fixture_dir/ca.crt"
export EDUGRADE_TEST_MINIO_ACCESS_KEY="$MINIO_ROOT_USER"
export EDUGRADE_TEST_MINIO_SECRET_KEY="$MINIO_ROOT_PASSWORD"
if node scripts/ci/run-postgres-tests.mjs "$@"; then
  record "PostgreSQL gate passed with disposable TLS MinIO"
else
  result=$?
  record "PostgreSQL gate failed with exit $result"
  exit "$result"
fi
