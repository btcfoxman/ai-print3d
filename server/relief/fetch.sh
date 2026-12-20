#!/bin/sh
# Only executed by the image builder. No weight downloads at runtime.
set -eu
path=onnx-community/depth-anything-v2-small/resolve/4472b7362082ad9968fee890ca0f1e5aca36b93d/onnx/model_quantized.onnx
sha=fcf51f1b230362b28690bb9d1809bf0431f29cad20534e3f589bd7285547f20d
for host in hf-mirror.com huggingface.co; do
  if curl -fsL --proto '=https' --proto-redir '=https' --max-time 160 --connect-timeout 12 --speed-limit 24000 --speed-time 20 -o /opt/relief/small.onnx "https://$host/$path" &&
     echo "$sha  /opt/relief/small.onnx" | sha256sum -c -; then
    exit 0
  fi
done
echo "Unable to verify depth model" >&2
exit 1
