#!/usr/bin/env bash
set -euo pipefail

stack=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
runtime=$1
stage=$2
mode=${3:-start}
guard=/var/lib/surdata/gpu-in-use
lock=/var/lib/surdata/gpu-in-use.lock
owner=surdata-maas-minimax-h3
previous=surdata-maas-glm47
glm=surdata-maas-glm47-ctx73728
container=surdata-maas-minimax-h3-engine
owned=0
backend_pid=
engine_started=0

replace_guard() {
    sudo -n flock "$lock" bash -c '
        set -eu
        path=$1 expected=$2 incoming=$3
        grep -qx "owner=$expected" "$path"
        tmp=$(mktemp "$(dirname "$path")/.h3-maas-guard.XXXXXXXX")
        install -m 0644 "$incoming" "$tmp"
        mv -T "$tmp" "$path"
    ' _ "$guard" "$1" "$2"
}

finish() {
    local rc=$?
    trap - EXIT TERM INT
    set +e
    if [[ -n "$backend_pid" ]]; then
        kill "$backend_pid" 2>/dev/null
        wait "$backend_pid" 2>/dev/null
    fi
    if (( engine_started )); then
        sudo -n docker logs "$container" >"$runtime/engine.log" 2>&1
        sudo -n docker stop --timeout 15 "$container" >/dev/null
        sudo -n docker rm "$container" >/dev/null
    fi
    if (( owned )) && sudo -n grep -qx "owner=$owner" "$guard"; then
        if sudo -n docker start "$glm"; then
            for _ in {1..170}; do
                if curl -fsS --max-time 2 http://127.0.0.1:18184/v1/models | jq -e 'any(.data[]; .id == "glm-4.7-flash")' >/dev/null 2>&1; then
                    pid=$(sudo -n docker inspect -f '{{.State.Pid}}' "$glm")
                    sed "s/^pid=.*/pid=$pid/" "$runtime/previous-owner" >"$runtime/restored-owner"
                    replace_guard "$owner" "$runtime/restored-owner" || rc=1
                    break
                fi
                sleep 2
            done
        fi
        sudo -n grep -qx "owner=$previous" "$guard" || rc=1
    fi
    exit "$rc"
}

trap finish EXIT
trap 'exit 143' TERM INT
test -s "$runtime/channel-key"
test -s "$runtime/workflow.json"
test -s "$runtime/video-config.json"
test -d "$stage/core"
test -d "$stage/deps"
mkdir -p "$runtime/output" "$runtime/profile"
printf 'owner=%s\npid=%s\nsince=%s\npurpose=MiniMax H3 private New API video channel\nmode=hold\nhost=%s\n' \
    "$owner" "$$" "$(date -Is)" "$(hostname)" >"$runtime/desired-owner"
if [[ "$mode" == adopt ]]; then
    test "$(sudo -n docker inspect -f '{{.State.Running}}' "$container")" = true
    test "$(sudo -n docker inspect -f '{{.State.Running}}' "$glm")" = false
    grep -qx "owner=$previous" "$runtime/previous-owner"
    replace_guard "$owner" "$runtime/desired-owner"
    owned=1
    engine_started=1
else
    test "$mode" = start
    sudo -n grep -qx "owner=$previous" "$guard"
    test "$(sudo -n docker inspect -f '{{.State.Running}}' "$glm")" = true
    cp "$guard" "$runtime/previous-owner"
    replace_guard "$previous" "$runtime/desired-owner"
    owned=1
    sudo -n docker stop --timeout 20 "$glm"
    test -z "$(nvidia-smi --query-compute-apps=pid --format=csv,noheader | tr -d '[:space:]')"
    sudo -n docker run -d --name "$container" --network host --gpus all \
    --memory 52g --memory-swap 52g --user "$(id -u):$(id -g)" -e PYTHONPATH=/stage/deps -e HOME=/tmp \
    -e PYTORCH_CUDA_ALLOC_CONF=expandable_segments:True -e PYTHONDONTWRITEBYTECODE=1 \
    -v "$stage/core:/stage/core:ro" -v "$stage/deps:/stage/deps:ro" \
    -v "$stage/h3-model-paths.yaml:/stage/h3-model-paths.yaml:ro" \
    -v "$runtime/profile:/stage/profile:rw" -v "$runtime/output:/stage/output:rw" \
    -v /model/MiniMax-H3:/weights/h3:ro -v /mnt/sas-models/MiniMax-H3/text_encoders:/weights/h3-text:ro \
    --workdir /stage/core --entrypoint python3 surcache-benchmark/vllm033-lmcache059-mp:v1 \
    -u main.py --offline --listen 127.0.0.1 --port 18188 --disable-all-custom-nodes \
        --base-directory /stage/profile --output-directory /stage/output --extra-model-paths-config /stage/h3-model-paths.yaml
    engine_started=1
fi
python3 -u "$stack/server.py" --state "$runtime/state" --output "$runtime/output" \
    --workflow "$runtime/workflow.json" --key-file "$runtime/channel-key" --video-config "$runtime/video-config.json" &
backend_pid=$!
for _ in {1..55}; do
    if curl -fsS --max-time 2 http://127.0.0.1:18245/healthz >/dev/null 2>&1; then
        break
    fi
    kill -0 "$backend_pid"
    test "$(sudo -n docker inspect -f '{{.State.Running}}' "$container")" = true
    sleep 2
done
curl -fsS --max-time 3 http://127.0.0.1:18245/healthz >/dev/null
sudo -n docker exec "$container" python3 -c \
    'import torch, comfy_kitchen as ck; assert ck.sol_attn_is_available(torch.device("cuda:0"))'
echo "MiniMax H3 ready"
wait "$backend_pid"
