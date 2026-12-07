import {
  state,
  DRAG_THRESHOLD_PX,
  MIN_DRAW_SIZE,
  ZOOM_WHEEL_OUT,
  ZOOM_WHEEL_IN,
} from "../core/state.js";
import { byId, toast } from "../core/ui.js";
import type { Keypoint, Label, Point, Tool } from "../core/types.js";
import { canvasToImg, imgToCanvas, clampLabel, translateLabel } from "./geometry.js";
import type { Box } from "./geometry.js";
import { canvas, wrap, clampPan, zoomAt } from "./view.js";
import { redraw } from "./draw.js";
import { renderLabelList } from "../labels/panel.js";
import { saveHistory, triggerSave, labelsEdited } from "../labels/store.js";

const HANDLE_HIT_RADIUS = 8;
const PRECISION_SCALE = 0.1;

interface PanGesture {
  start: Point;
  origin: Point;
  button: number;
}

interface DragGesture {
  mode: "move" | "resize";
  handle: string | null;
  start: Point;
  moved: boolean;
  orig: Box & { keypoints: Keypoint[] | null };
}

// The virtual pointer of a left-button gesture. `last` is the previous
// physical position (null after pointer lock is lost), `keypoint` the pose
// point being placed, which follows the pointer until release.
interface PointerGesture {
  last: Point | null;
  pos: Point;
  precise: boolean;
  lockRequested?: boolean;
  keypoint?: Point;
}

// Pan in progress: where it started and the pan offset at that moment.
let pan: PanGesture | null = null;
// Move/resize of the selected label in progress. `orig` is the label's
// geometry when the drag began; `moved` flips once it passes the threshold.
let drag: DragGesture | null = null;
let pointer: PointerGesture | null = null;
let suppressContextMenu = false;
// macOS fires `contextmenu` for Ctrl+left-click, our fine-placement gesture.
let ctrlClick = false;
// MouseEvent.buttons bit for each MouseEvent.button.
const BUTTON_MASK = [1, 4, 2];

export function setTool(tool: Tool): void {
  state.tool = tool;
  cancelDrawing();
  document
    .querySelectorAll<HTMLElement>(".tool-btn")
    .forEach((b) => b.classList.toggle("active", b.dataset.tool === tool));
  wrap.classList.toggle("tool-pan", tool === "pan");
  redraw();
}

// Ends whatever the pointer is doing (drag, pan, bbox or pose-box draw)
// without committing it. A finished pose box and its keypoints survive.
function abortGesture(): void {
  if (drag?.moved) triggerSave();
  drag = null;
  pan = null;
  clearPointer();
  wrap.classList.toggle("tool-pan", state.tool === "pan" || state.spaceDown);
  if (state.poseBox && !state.poseBox.end) state.poseBox = null;
  state.drawing = false;
}

export function cancelDrawing(): void {
  abortGesture();
  state.poseBox = null;
  state.posePoints = [];
}

function mousePos(e: MouseEvent): Point {
  const rect = canvas.getBoundingClientRect();
  return { x: e.clientX - rect.left, y: e.clientY - rect.top };
}

function clearPointer(): void {
  pointer = null;
  state.precisionPointer = null;
  canvas.style.removeProperty("cursor");
  if (document.pointerLockElement === canvas) document.exitPointerLock();
}

// Precision mode scales cursor movement, so the OS cursor would otherwise
// wander off the canvas (ending mousemove delivery) long before the virtual
// one moved. Pointer lock pins the OS cursor and reports raw deltas instead.
document.addEventListener("pointerlockchange", () => {
  // Unlocked (e.g. Esc): the OS cursor is elsewhere; resync without a jump.
  if (pointer && document.pointerLockElement !== canvas) pointer.last = null;
});

// Keeps the virtual pointer inside the visible part of the image.
function clampToImage(p: Point): Point {
  const a = imgToCanvas(0, 0);
  const b = imgToCanvas(state.imgWidth, state.imgHeight);
  return {
    x: Math.min(Math.max(p.x, Math.max(a.x, 0)), Math.min(b.x, wrap.clientWidth)),
    y: Math.min(Math.max(p.y, Math.max(a.y, 0)), Math.min(b.y, wrap.clientHeight)),
  };
}

function placementPos(e: MouseEvent): Point {
  const physical = mousePos(e);
  if (!pointer) return physical;
  // Integrate movement so toggling Ctrl never jumps back to the OS cursor.
  const scale = e.ctrlKey ? PRECISION_SCALE : 1;
  const locked = document.pointerLockElement === canvas;
  const last = pointer.last ?? physical;
  const dx = locked ? e.movementX : physical.x - last.x;
  const dy = locked ? e.movementY : physical.y - last.y;
  pointer.pos = { x: pointer.pos.x + dx * scale, y: pointer.pos.y + dy * scale };
  pointer.last = physical;
  pointer.precise ||= e.ctrlKey;
  if (pointer.precise) {
    pointer.pos = clampToImage(pointer.pos);
    state.precisionPointer = pointer.pos;
    canvas.style.cursor = "none";
    // Once per gesture: re-requesting after Esc would trap the cursor again.
    if (!locked && !pointer.lockRequested && e.type === "mousemove") {
      pointer.lockRequested = true;
      canvas.requestPointerLock?.();
    }
  }
  if (pointer.keypoint) Object.assign(pointer.keypoint, canvasToImg(pointer.pos.x, pointer.pos.y));
  return pointer.pos;
}

function labelAt(cx: number, cy: number): number {
  const ip = canvasToImg(cx, cy);
  for (let i = state.labels.length - 1; i >= 0; i--) {
    const a = state.labels[i];
    if (ip.x >= a.x1 && ip.x <= a.x2 && ip.y >= a.y1 && ip.y <= a.y2) return i;
  }
  return -1;
}

// Name of the selected label's resize handle under (cx, cy): a compass point
// such as "nw" or "e", or null.
function handleAt(cx: number, cy: number): string | null {
  const a = state.labels[state.selectedLabel];
  if (!a) return null;
  const p1 = imgToCanvas(a.x1, a.y1);
  const p2 = imgToCanvas(a.x2, a.y2);
  const mx = (p1.x + p2.x) / 2;
  const my = (p1.y + p2.y) / 2;
  const handles: Record<string, [number, number]> = {
    nw: [p1.x, p1.y],
    ne: [p2.x, p1.y],
    sw: [p1.x, p2.y],
    se: [p2.x, p2.y],
    n: [mx, p1.y],
    s: [mx, p2.y],
    w: [p1.x, my],
    e: [p2.x, my],
  };
  for (const [name, [hx, hy]] of Object.entries(handles)) {
    if (Math.abs(cx - hx) < HANDLE_HIT_RADIUS && Math.abs(cy - hy) < HANDLE_HIT_RADIUS) return name;
  }
  return null;
}

function startDrag(
  mode: DragGesture["mode"],
  handle: string | null,
  pos: Point,
  label: Label,
): void {
  drag = {
    mode,
    handle,
    start: pos,
    moved: false,
    orig: {
      x1: label.x1,
      y1: label.y1,
      x2: label.x2,
      y2: label.y2,
      keypoints: label.keypoints ? label.keypoints.map((k) => ({ x: k.x, y: k.y, v: k.v })) : null,
    },
  };
}

function selectLabel(index: number): void {
  if (state.selectedLabel === index) return;
  state.selectedLabel = index;
  renderLabelList();
  redraw();
}

function updateDrag(pos: Point): void {
  const a = state.labels[state.selectedLabel];
  if (!a || !drag) return;
  // Save history once, before the first edit, so undo
  // restores the pre-drag state rather than an intermediate frame.
  if (!drag.moved) {
    const distance = Math.abs(pos.x - drag.start.x) + Math.abs(pos.y - drag.start.y);
    // Precision edits can be smaller than the normal click/drag threshold.
    if (!distance || (!pointer?.precise && distance <= DRAG_THRESHOLD_PX)) return;
    saveHistory();
    drag.moved = true;
  }
  const dx = (pos.x - drag.start.x) / state.zoom;
  const dy = (pos.y - drag.start.y) / state.zoom;
  const { orig, handle } = drag;
  if (drag.mode === "move") {
    Object.assign(a, translateLabel(orig, dx, dy, state.imgWidth, state.imgHeight));
    return;
  }
  if (!handle) return;
  // Keypoints stay where they are during a resize; drag them separately.
  const x1 = handle.includes("w") ? orig.x1 + dx : orig.x1;
  const x2 = handle.includes("e") ? orig.x2 + dx : orig.x2;
  const y1 = handle.includes("n") ? orig.y1 + dy : orig.y1;
  const y2 = handle.includes("s") ? orig.y2 + dy : orig.y2;
  Object.assign(a, clampLabel({ ...a, x1, y1, x2, y2 }, state.imgWidth, state.imgHeight));
}

function isTooSmall(start: Point, end: Point): boolean {
  return Math.abs(end.x - start.x) < MIN_DRAW_SIZE || Math.abs(end.y - start.y) < MIN_DRAW_SIZE;
}

// `p1`/`p2` are image coordinates.
function addLabel(
  type: Label["type"],
  p1: Point,
  p2: Point,
  extra: { keypoints?: Keypoint[] } = {},
): void {
  saveHistory();
  const box = {
    class_id: state.selectedClass,
    x1: Math.min(p1.x, p2.x),
    y1: Math.min(p1.y, p2.y),
    x2: Math.max(p1.x, p2.x),
    y2: Math.max(p1.y, p2.y),
  };
  const label: Label =
    type === "pose" ? { type, ...box, keypoints: extra.keypoints ?? [] } : { type, ...box };
  state.labels.push(clampLabel(label, state.imgWidth, state.imgHeight));
  labelsEdited();
}

export function finishPose(): void {
  if (!state.poseBox?.end) return;
  const keypoints = state.posePoints.map((p) => ({ x: p.x, y: p.y, v: 2 }));
  const { start, end } = state.poseBox;
  state.poseBox = null;
  state.posePoints = [];
  addLabel("pose", start, end, { keypoints });
}

canvas.addEventListener("mousedown", (e) => {
  if (state.reindexing || !state.imgEl) return;
  ctrlClick = e.button === 0 && e.ctrlKey;
  // A press while a gesture is still tracked means its mouseup was missed
  // (e.g. released outside the window); drop it. Another button pressed while
  // the tracked one is still held leaves the gesture alone.
  if (pointer && (e.button === 0 || !(e.buttons & BUTTON_MASK[0]))) abortGesture();
  if (pan && (e.button === pan.button || !(e.buttons & BUTTON_MASK[pan.button]))) abortGesture();
  if (pan || pointer) return;
  const pos = mousePos(e);

  const quickPan = e.button === 2 && e.shiftKey;
  if (e.button === 2) suppressContextMenu = quickPan;
  if (quickPan || (e.button === 0 && (state.spaceDown || state.tool === "pan"))) {
    e.preventDefault();
    pan = { start: pos, origin: { ...state.pan }, button: e.button };
    wrap.classList.add("tool-pan");
    return;
  }
  if (e.button !== 0) return;
  pointer = { last: pos, pos, precise: false };
  placementPos(e);
  state.mousePos = pos;

  // A handle of the selected label resizes it.
  const handle = handleAt(pos.x, pos.y);
  if (handle) {
    startDrag("resize", handle, pos, state.labels[state.selectedLabel]);
    return;
  }

  // Any label selects it and may start a move.
  const hit = labelAt(pos.x, pos.y);
  if (hit !== -1) {
    selectLabel(hit);
    startDrag("move", null, pos, state.labels[hit]);
    return;
  }

  // Empty space deselects and starts drawing.
  selectLabel(-1);
  if (!state.classes[state.selectedClass]) {
    toast("Add a class first", "error");
    return;
  }
  if (state.tool === "bbox") {
    state.drawing = true;
    state.drawStart = pos;
  } else if (state.tool === "pose") {
    // Pending pose geometry is kept in image coordinates so zoom, fit and
    // resize cannot detach it from the image.
    const point = canvasToImg(pos.x, pos.y);
    if (!state.poseBox) {
      state.poseBox = { start: point, end: null };
      state.drawing = true;
    } else {
      state.posePoints.push(point);
      pointer.keypoint = point;
    }
  }
});

canvas.addEventListener("mousemove", (e) => {
  // The tracked button was released where we could not see it.
  if (pointer && !(e.buttons & BUTTON_MASK[0])) abortGesture();
  if (pan && !(e.buttons & BUTTON_MASK[pan.button])) abortGesture();
  const pos = placementPos(e);
  state.mousePos = pos;
  const ip = canvasToImg(pos.x, pos.y);
  byId("st-pos").textContent = `x ${Math.round(ip.x)}, y ${Math.round(ip.y)}`;

  if (pan) {
    state.pan.x = pan.origin.x + (pos.x - pan.start.x);
    state.pan.y = pan.origin.y + (pos.y - pan.start.y);
    state.fitted = false;
    clampPan();
    redraw();
  } else if (drag) {
    updateDrag(pos);
    redraw();
  } else if (state.drawing || (state.tool === "pose" && state.poseBox)) {
    // Only the in-progress shape follows the cursor; idle moves skip the
    // full-image redraw.
    redraw();
  }
});

window.addEventListener("mouseup", (e) => {
  if (state.reindexing) {
    cancelDrawing();
    return;
  }
  if (pan) {
    if (e.button !== pan.button) return;
    pan = null;
    wrap.classList.toggle("tool-pan", state.tool === "pan" || state.spaceDown);
    return;
  }
  if (e.button !== 0 || !pointer) return;
  const pos = placementPos(e);
  state.mousePos = pos;
  if (drag) {
    updateDrag(pos);
    const moved = drag.moved;
    drag = null;
    clearPointer();
    if (moved) triggerSave();
    redraw();
    return;
  }
  clearPointer();
  if (state.drawing && state.tool === "bbox") {
    state.drawing = false;
    const start = state.drawStart;
    if (start && !isTooSmall(start, pos)) {
      addLabel("bbox", canvasToImg(start.x, start.y), canvasToImg(pos.x, pos.y));
    }
  } else if (state.drawing && state.tool === "pose" && state.poseBox && !state.poseBox.end) {
    state.drawing = false;
    const start = state.poseBox.start;
    if (isTooSmall(imgToCanvas(start.x, start.y), pos)) {
      state.poseBox = null;
      redraw();
      return;
    }
    state.poseBox.end = canvasToImg(pos.x, pos.y);
    toast("Click to add keypoints, press Enter to finish");
  }
  redraw();
});

// The Wails runtime opens the native canvas menu from a window-level
// `contextmenu` listener and ignores defaultPrevented, so every right-click
// this handler consumes (quick-pan end, Ctrl+click, pose finish) must also
// stopPropagation to keep that menu from opening.
canvas.addEventListener("contextmenu", (e) => {
  e.preventDefault();
  if (suppressContextMenu || e.shiftKey) {
    suppressContextMenu = false;
    e.stopPropagation();
    return;
  }
  if (ctrlClick) {
    ctrlClick = false;
    e.stopPropagation();
    return;
  }
  if (state.tool === "pose" && state.poseBox?.end && state.posePoints.length > 0) {
    e.stopPropagation();
    finishPose();
  }
});

// Losing focus drops the live pointer gesture but keeps a pose in progress.
window.addEventListener("blur", () => {
  abortGesture();
  redraw();
});

canvas.addEventListener(
  "wheel",
  (e) => {
    e.preventDefault();
    const pos = mousePos(e);
    zoomAt(state.zoom * (e.deltaY > 0 ? ZOOM_WHEEL_OUT : ZOOM_WHEEL_IN), pos.x, pos.y);
  },
  { passive: false },
);

document
  .querySelectorAll<HTMLElement>(".tool-btn")
  // index.html gives every .tool-btn a data-tool of a valid Tool.
  .forEach((b) => b.addEventListener("click", () => setTool(b.dataset.tool as Tool)));
