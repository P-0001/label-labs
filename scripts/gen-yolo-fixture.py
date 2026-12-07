#!/usr/bin/env python3
"""Generate the tiny deterministic YOLO fixture used by detect_parity_test.go.

Run from the repo root:
    uv run --with onnx --with numpy scripts/gen-yolo-fixture.py

Writes backend/internal/infer/testdata/{tiny_yolo.onnx,parity.png}. The golden
detections (parity_golden.json) are produced by the Go test itself:
    LL_UPDATE_GOLDEN=1 go -C backend test ./internal/infer -run TestDetectParity

Model: input [1,3,64,64] -> Conv(3->8, k=8, stride=8, seeded weights) -> Sigmoid
-> Reshape -> Mul(scale) -> Add(offset) [1,8,64], i.e. YOLOv8 layout with 4 box
features (cx,cy,w,h in input pixels) + 4 class scores over 64 candidates. The
conv/sigmoid make the runtime do real float math, so the output depends on
ORT numerics rather than being a constant.

Output is deterministic for a fixed onnx package version (seeded RandomState,
fixed producer fields); a different onnx release may serialize different bytes
but computes the same function.
"""
import os
import struct
import zlib

import numpy as np
import onnx
from onnx import TensorProto, helper, numpy_helper

OUT = os.path.join(os.path.dirname(__file__), "..", "backend", "internal", "infer", "testdata")
NAMES = "{0: 'cat', 1: 'dog', 2: 'bird', 3: \"fish's tank\"}"
NC, SIZE, K = 4, 64, 8


def model():
    rng = np.random.RandomState(23)
    w = (rng.randn(4 + NC, 3, K, K) * 0.35).astype(np.float32)
    b = (rng.randn(4 + NC) * 0.5).astype(np.float32)
    b[4:] += np.array([-2.0, -2.0, -2.0, -2.0], np.float32)  # few class scores clear the 0.5 threshold
    # Boxes stay inside the letterboxed content of the 96x60 image (64x40 at y 12..52 in the
    # 64x64 input): cx 16..48, cy 20..44, w,h 4..12 -> never clamped to the image edges.
    scale = np.array([32, 24, 8, 8] + [1] * NC, np.float32).reshape(1, 4 + NC, 1)
    offset = np.array([16, 20, 4, 4] + [0] * NC, np.float32).reshape(1, 4 + NC, 1)
    shape = np.array([1, 4 + NC, -1], np.int64)
    nodes = [
        helper.make_node("Conv", ["images", "w", "b"], ["c"], kernel_shape=[K, K], strides=[K, K]),
        helper.make_node("Sigmoid", ["c"], ["s"]),
        helper.make_node("Reshape", ["s", "shape"], ["r"]),
        helper.make_node("Mul", ["r", "scale"], ["m"]),
        helper.make_node("Add", ["m", "offset"], ["output0"]),
    ]
    graph = helper.make_graph(
        nodes, "tiny_yolo",
        [helper.make_tensor_value_info("images", TensorProto.FLOAT, [1, 3, SIZE, SIZE])],
        [helper.make_tensor_value_info("output0", TensorProto.FLOAT, [1, 4 + NC, (SIZE // K) ** 2])],
        [numpy_helper.from_array(a, n) for n, a in (("w", w), ("b", b), ("scale", scale), ("offset", offset), ("shape", shape))],
    )
    m = helper.make_model(graph, opset_imports=[helper.make_opsetid("", 13)], ir_version=8)
    m.producer_name = "labellabs-fixture"
    m.metadata_props.add(key="names", value=NAMES)
    onnx.checker.check_model(m)
    return m


def png(path, w, h, px):
    raw = b"".join(b"\x00" + bytes(px[y * w * 3:(y + 1) * w * 3]) for y in range(h))
    def chunk(t, d):
        c = struct.pack(">I", len(d)) + t + d
        return c + struct.pack(">I", zlib.crc32(t + d) & 0xFFFFFFFF)
    data = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
    data += chunk(b"IDAT", zlib.compress(raw, 9)) + chunk(b"IEND", b"")
    open(path, "wb").write(data)


def image():
    # Non-square (96x60) so letterbox scale/padding is exercised: structured blobs + gradient.
    w, h = 96, 60
    rng = np.random.RandomState(7)
    yy, xx = np.mgrid[0:h, 0:w]
    img = np.stack([xx * 255 / w, yy * 255 / h, (xx + yy) * 255 / (w + h)], -1)
    for _ in range(6):
        cx, cy, r = rng.randint(0, w), rng.randint(0, h), rng.randint(6, 18)
        mask = (xx - cx) ** 2 + (yy - cy) ** 2 < r * r
        img[mask] = rng.randint(0, 256, 3)
    return w, h, img.clip(0, 255).astype(np.uint8).reshape(-1)


if __name__ == "__main__":
    os.makedirs(OUT, exist_ok=True)
    onnx.save(model(), os.path.join(OUT, "tiny_yolo.onnx"))
    w, h, px = image()
    png(os.path.join(OUT, "parity.png"), w, h, px)
