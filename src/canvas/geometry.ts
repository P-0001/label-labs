import { state } from "../core/state.js";
import type { Keypoint, Label, Point } from "../core/types.js";

// What clamping and translating need from a label; a drag snapshot qualifies too.
export interface Box {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  keypoints?: Keypoint[] | null;
}

export function canvasToImg(cx: number, cy: number): Point {
  return { x: (cx - state.pan.x) / state.zoom, y: (cy - state.pan.y) / state.zoom };
}

export function imgToCanvas(ix: number, iy: number): Point {
  return { x: ix * state.zoom + state.pan.x, y: iy * state.zoom + state.pan.y };
}

function mapKeypoints(label: Box, fn: (k: Keypoint) => Keypoint): { keypoints?: Keypoint[] } {
  return Array.isArray(label.keypoints) ? { keypoints: label.keypoints.map(fn) } : {};
}

// Normalize a label so x1/y1 is the top-left corner and every point lies
// inside a width x height image.
export function clampLabel<T extends Box>(a: T, width: number, height: number): T {
  if (!(width > 0 && height > 0)) return { ...a };
  const clamp = (v: number, max: number) => Math.max(0, Math.min(max, v));
  return {
    ...a,
    x1: clamp(Math.min(a.x1, a.x2), width),
    y1: clamp(Math.min(a.y1, a.y2), height),
    x2: clamp(Math.max(a.x1, a.x2), width),
    y2: clamp(Math.max(a.y1, a.y2), height),
    ...mapKeypoints(a, (k) => ({ ...k, x: clamp(k.x, width), y: clamp(k.y, height) })),
  };
}

// Move a label by (dx, dy), stopping at the image edge so its size is kept.
export function translateLabel<T extends Box>(
  a: T,
  dx: number,
  dy: number,
  width: number,
  height: number,
): T {
  const x1 = Math.min(a.x1, a.x2);
  const x2 = Math.max(a.x1, a.x2);
  const y1 = Math.min(a.y1, a.y2);
  const y2 = Math.max(a.y1, a.y2);
  const tx = Math.max(-x1, Math.min(width - x2, dx));
  const ty = Math.max(-y1, Math.min(height - y2, dy));
  const moved = {
    ...a,
    x1: x1 + tx,
    y1: y1 + ty,
    x2: x2 + tx,
    y2: y2 + ty,
    ...mapKeypoints(a, (k) => ({ ...k, x: k.x + tx, y: k.y + ty })),
  };
  return clampLabel(moved, width, height);
}

// The YOLO .txt line for a label, matching the Go writer (label.LabelToYoloLine):
// box clamped to the image, normalised to 0..1, six decimals; pose labels add
// a "kx ky v" triplet per keypoint.
export function labelToYoloLine(a: Label, width: number, height: number): string {
  const clamp = (v: number, max: number) => Math.max(0, Math.min(max, v));
  const x1 = clamp(Math.min(a.x1, a.x2), width);
  const x2 = clamp(Math.max(a.x1, a.x2), width);
  const y1 = clamp(Math.min(a.y1, a.y2), height);
  const y2 = clamp(Math.max(a.y1, a.y2), height);
  const fields: (number | string)[] = [
    a.class_id,
    ((x1 + x2) / 2 / width).toFixed(6),
    ((y1 + y2) / 2 / height).toFixed(6),
    ((x2 - x1) / width).toFixed(6),
    ((y2 - y1) / height).toFixed(6),
  ];
  if (a.type === "pose") {
    for (const k of a.keypoints || [])
      fields.push(
        (clamp(k.x, width) / width).toFixed(6),
        (clamp(k.y, height) / height).toFixed(6),
        k.v,
      );
  }
  return fields.join(" ");
}
