#!/bin/sh
# Disposable, credential-free container checks for each published architecture.
set -eu
image=${1:?image required}
platform=${2:-linux/amd64}
name="jianjia-image-test-${platform##*/}-$$"
cleanup() { docker rm -fv "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT
trap 'exit 130' HUP INT TERM
docker run -d --platform "$platform" --name "$name" "$image" >/dev/null
ready=0
for attempt in $(seq 1 60); do
    if docker exec "$name" curl --noproxy '*' --fail --silent http://127.0.0.1:11984/api/platform/auth/status \
        | jq -e '.initialized == false and .can_setup == true' >/dev/null 2>&1; then
        ready=1
        break
    fi
    sleep 1
done
if [ "$ready" -ne 1 ]; then docker logs "$name"; exit 1; fi
docker exec "$name" sh -ec '
    ffmpeg -hide_banner -encoders 2>/dev/null | grep -q libx264
    ffprobe -version >/dev/null
    ffmpeg -v error -f lavfi -i testsrc2=size=64x64:rate=1 -frames:v 1 -c:v libx264 -y /tmp/image-smoke.mkv
    ffmpeg -v error -xerror -i /tmp/image-smoke.mkv -frames:v 1 -f null -
    curl --noproxy "*" --fail --silent http://127.0.0.1:11984/platform/ | grep -q "见家 NVR"
    test "$(curl --noproxy "*" --silent --output /dev/null --write-out "%{http_code}" http://127.0.0.1:11984/)" = 302
    test "$(curl --noproxy "*" --silent --output /dev/null --write-out "%{redirect_url}" http://127.0.0.1:11984/)" = http://127.0.0.1:11984/platform/
    curl --noproxy "*" --fail --silent http://127.0.0.1:11984/video-rtc.js | grep -q "class VideoRTC"
    test "$(curl --noproxy "*" --silent --output /dev/null --write-out "%{http_code}" http://127.0.0.1:11984/api/config)" = 428
    test "$(stat -c %a /config/jianjia-nvr.yaml)" = 600
'
# These credentials exist only inside this empty, disposable test container.
printf '%s\n' image-test-admin '镜像测试管理员' test-only-image-password \
    | docker exec -i "$name" jianjia-init --stdin
docker exec "$name" sh -ec '
    test "$(curl --noproxy "*" --silent --output /dev/null --write-out "%{http_code}" http://127.0.0.1:11984/api/config)" = 401
    curl --noproxy "*" --fail --silent http://127.0.0.1:11984/api/platform/auth/status | jq -e ".initialized == true" >/dev/null
    test "$(stat -c %a /data/identity/accounts.db)" = 600
'
if printf '%s\n' image-test-admin '重复初始化' test-only-image-password \
    | docker exec -i "$name" jianjia-init --stdin; then
    echo '初始化工具错误地接受了第二次初始化。' >&2
    exit 1
fi
docker exec "$name" sh -c 'printf "\n# smoke-preserve-config\n" >> /config/jianjia-nvr.yaml'
docker restart "$name" >/dev/null
ready=0
for attempt in $(seq 1 60); do
    if docker exec "$name" curl --noproxy '*' --fail --silent http://127.0.0.1:11984/api/platform/auth/status \
        | jq -e '.initialized == true' >/dev/null 2>&1; then
        ready=1
        break
    fi
    sleep 1
done
if [ "$ready" -ne 1 ]; then docker logs "$name"; exit 1; fi
docker exec "$name" grep -q '^# smoke-preserve-config$' /config/jianjia-nvr.yaml
printf 'Container smoke check passed: %s\n' "$platform"
