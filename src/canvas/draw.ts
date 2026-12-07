import type { Label, Point } from "../core/types.js";
import { state, LABEL_FONT, LABEL_H, KEYPOINT_FONT, DEFAULT_CLASS } from "../core/state.js";
import { imgToCanvas } from "./geometry.js";
import { canvas, ctx } from "./view.js";
import { getClassColor, getClassName } from "../classes/palette.js";

const HANDLE_RADIUS = 4;
const KEYPOINT_RADIUS = 5;
const LABEL_PAD_X = 12;

// Caption rectangles drawn during the current redraw. A caption that would
// overlap one already drawn is skipped, so auto-label dropping many boxes
// close together does not produce a stack of unreadable text. The selected
// label's caption always shows.
interface CaptionRect {
  x: number;
  y: number;
  w: number;
  h: number;
}

const drawnCaptions: CaptionRect[] = [];

export function redraw(): void {
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  if (!state.imgEl) return;

  ctx.drawImage(
    state.imgEl,
    state.pan.x,
    state.pan.y,
    state.imgWidth * state.zoom,
    state.imgHeight * state.zoom,
  );

  drawnCaptions.length = 0;
  state.labels.forEach((a, i) => drawLabel(a, i === state.selectedLabel));

  if (state.drawing && state.tool === "bbox" && state.drawStart && state.mousePos) {
    drawTempBox(state.drawStart, state.mousePos);
  }
  if (state.tool === "pose") {
    if (state.poseBox) {
      const { start, end } = state.poseBox;
      const to = end ? imgToCanvas(end.x, end.y) : state.mousePos;
      if (to) drawTempBox(imgToCanvas(start.x, start.y), to);
    }
    drawTempPosePoints();
  }
  if (state.precisionPointer) {
    const { x, y } = state.precisionPointer;
    ctx.save();
    ctx.beginPath();
    ctx.moveTo(x - 7, y);
    ctx.lineTo(x + 7, y);
    ctx.moveTo(x, y - 7);
    ctx.lineTo(x, y + 7);
    ctx.strokeStyle = "#000";
    ctx.lineWidth = 3;
    ctx.stroke();
    ctx.strokeStyle = "#fff";
    ctx.lineWidth = 1;
    ctx.stroke();
    ctx.restore();
  }
}

function rgba(hex: string, alpha: number): string {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
  return `rgba(${r},${g},${b},${alpha})`;
}

// Caption ink for a class colour: navy on light colours, white on dark ones
// (Rec.709 luma, 0.6 threshold).
function captionInk(hex: string): string {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b > 0.6 ? "#001233" : "#ffffff";
}

function selectedClassColor(): string {
  return state.classes[state.selectedClass]?.color || DEFAULT_CLASS.color;
}

function dot(x: number, y: number, radius: number): void {
  ctx.beginPath();
  ctx.arc(x, y, radius, 0, Math.PI * 2);
  ctx.fill();
  ctx.stroke();
}

function drawLabel(a: Label, selected: boolean): void {
  const col = getClassColor(a.class_id);
  const p1 = imgToCanvas(a.x1, a.y1);
  const p2 = imgToCanvas(a.x2, a.y2);

  ctx.strokeStyle = col;
  ctx.fillStyle = rgba(col, selected ? 0.11 : 0.035);
  ctx.lineWidth = selected ? 2 : 1.5;
  ctx.setLineDash([]);
  ctx.beginPath();
  ctx.rect(p1.x, p1.y, p2.x - p1.x, p2.y - p1.y);
  ctx.fill();
  ctx.stroke();
  ctx.setLineDash([]);

  if (selected) drawCenterCross(p1, p2, col);
  drawCaption(a, p1, col, selected);

  if (a.type === "pose" && a.keypoints) {
    ctx.fillStyle = col;
    ctx.strokeStyle = "white";
    ctx.lineWidth = 1.5;
    for (const kp of a.keypoints) {
      if (!kp.v) continue;
      const p = imgToCanvas(kp.x, kp.y);
      dot(p.x, p.y, KEYPOINT_RADIUS);
    }
  }

  if (selected) drawHandles(p1, p2, col);
}

function drawCaption(a: Label, p1: Point, col: string, selected: boolean): void {
  const name = getClassName(a.class_id);
  const text = a.confidence ? `${name} ${Math.round(a.confidence * 100)}%` : name;
  ctx.font = LABEL_FONT;
  const rect: CaptionRect = {
    x: p1.x - 1,
    y: p1.y - LABEL_H - 1,
    w: ctx.measureText(text).width + LABEL_PAD_X,
    h: LABEL_H,
  };
  const overlaps = (r: CaptionRect) =>
    rect.x < r.x + r.w && rect.x + rect.w > r.x && rect.y < r.y + r.h && rect.y + rect.h > r.y;
  if (!selected && drawnCaptions.some(overlaps)) return;
  drawnCaptions.push(rect);

  ctx.fillStyle = col;
  ctx.beginPath();
  ctx.roundRect(rect.x, rect.y, rect.w, rect.h, 4);
  ctx.fill();
  ctx.fillStyle = captionInk(col);
  ctx.textBaseline = "middle";
  ctx.fillText(text, p1.x + 5, p1.y - LABEL_H / 2 - 1);
  ctx.textBaseline = "alphabetic";
}

function drawHandles(p1: Point, p2: Point, col: string): void {
  const mx = (p1.x + p2.x) / 2;
  const my = (p1.y + p2.y) / 2;
  ctx.fillStyle = "white";
  ctx.strokeStyle = col;
  ctx.lineWidth = 2;
  for (const [x, y] of [
    [p1.x, p1.y],
    [p2.x, p1.y],
    [p1.x, p2.y],
    [p2.x, p2.y],
    [mx, p1.y],
    [p1.x, my],
    [p2.x, my],
    [mx, p2.y],
  ]) {
    dot(x, y, HANDLE_RADIUS);
  }
}

// A faint crosshair through the box centre, as a guide for where its middle
// is. Thin and semi-transparent so it doesn't obscure what's under the box.
function drawCenterCross(p1: Point, p2: Point, col: string): void {
  if (Math.abs(p2.x - p1.x) < 8 || Math.abs(p2.y - p1.y) < 8) return;
  const cx = (p1.x + p2.x) / 2;
  const cy = (p1.y + p2.y) / 2;
  ctx.save();
  ctx.strokeStyle = rgba(col, 0.25);
  ctx.lineWidth = 1;
  ctx.setLineDash([]);
  ctx.beginPath();
  ctx.moveTo(cx, p1.y);
  ctx.lineTo(cx, p2.y);
  ctx.moveTo(p1.x, cy);
  ctx.lineTo(p2.x, cy);
  ctx.stroke();
  ctx.restore();
}

function drawTempBox(p1: Point, p2: Point): void {
  const col = selectedClassColor();
  ctx.strokeStyle = col;
  ctx.fillStyle = rgba(col, 0.12);
  ctx.lineWidth = 2;
  ctx.setLineDash([5, 3]);
  ctx.beginPath();
  ctx.rect(p1.x, p1.y, p2.x - p1.x, p2.y - p1.y);
  ctx.fill();
  ctx.stroke();
  ctx.setLineDash([]);
  drawCenterCross(p1, p2, col);
}

function drawTempPosePoints(): void {
  const col = selectedClassColor();
  ctx.font = KEYPOINT_FONT;
  state.posePoints.forEach((img, i) => {
    const pt = imgToCanvas(img.x, img.y);
    ctx.fillStyle = col;
    ctx.strokeStyle = "white";
    ctx.lineWidth = 1.5;
    dot(pt.x, pt.y, KEYPOINT_RADIUS);
    ctx.fillStyle = "white";
    ctx.fillText(String(i + 1), pt.x + 7, pt.y - 5);
  });
}
