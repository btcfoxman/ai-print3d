"""Offline Depth Anything V2 Small inference. Stream RGBA in, inverse depth out."""
import sys
from pathlib import Path

import numpy as np
import onnxruntime as ort
from PIL import Image


def estimate(image):
    opts = ort.SessionOptions()
    opts.intra_op_num_threads = 2
    opts.inter_op_num_threads = 1
    opts.enable_cpu_mem_arena = False
    session = ort.InferenceSession(
        str(Path(__file__).with_name("small.onnx")),
        sess_options=opts,
        providers=["CPUExecutionProvider"],
    )
    width, height = image.size
    # ViT operates on 14px patches. Keep the aspect ratio and cap memory.
    size = tuple(14 * max(1, round(37 * n / max(width, height))) for n in image.size)
    rgb = np.asarray(image.convert("RGB").resize(size, Image.Resampling.BICUBIC), dtype=np.float32)
    rgb /= 255
    rgb -= (0.485, 0.456, 0.406)
    rgb /= (0.229, 0.224, 0.225)
    tensor = np.ascontiguousarray(rgb.transpose(2, 0, 1)[None])
    depth = session.run(None, {session.get_inputs()[0].name: tensor})[0].squeeze()
    if depth.ndim != 2 or not np.isfinite(depth).all() or np.ptp(depth) <= 0:
        raise ValueError("Invalid inverse depth")
    return Image.fromarray(depth).resize(image.size, Image.Resampling.BICUBIC)


if __name__ == "__main__":
    w, h = map(int, sys.argv[1:])
    if not 0 < w <= 1000 or not 0 < h <= 1000:
        raise ValueError("Invalid size")
    source = Image.frombytes("RGBA", (w, h), sys.stdin.buffer.read(w * h * 4))
    sys.stdout.buffer.write(np.asarray(estimate(source), dtype="<f4").tobytes())
