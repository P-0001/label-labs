import {
  state,
  ZOOM_MIN,
  ZOOM_MAX,
  ZOOM_BTN_IN,
  ZOOM_BTN_OUT,
  FIT_MARGIN,
  PAN_MARGIN_RATIO,
} from "../core/state.js";
import { byId } from "../core/ui.js";
import { redraw } from "./draw.js";

export const canvas = byId<HTMLCanvasElement>("main-canvas");
const context = canvas.getContext("2d");
if (!context) throw new Error("Canvas 2D context unavailable");
export const ctx: CanvasRenderingContext2D = context;
export const wrap = byId("canvas-wrap");
const zoomInput = byId<HTMLInputElement>("zoom-display");

export function resizeCanvas(): void {
  canvas.width = wrap.clientWidth;
  canvas.height = wrap.clientHeight;
  // A fit view is relative to the viewport, so recompute it when the viewport
  // changes. fitImage() only writes zoom/pan — the redraw is always ours.
  if (state.fitted && state.imgEl) fitImage();
  redraw();
}

// Zoom controls are only useful while an image is displayed.
export function setCanvasEmpty(empty: boolean): void {
  byId("zoom-controls").style.display = empty ? "none" : "flex";
}

export function fitImage(): void {
  if (!state.imgEl) return;
  const cw = wrap.clientWidth;
  const ch = wrap.clientHeight;
  const scale = Math.min(cw / state.imgWidth, ch / state.imgHeight) * FIT_MARGIN;
  state.zoom = scale;
  state.pan.x = (cw - state.imgWidth * scale) / 2;
  state.pan.y = (ch - state.imgHeight * scale) / 2;
  state.fitted = true;
  updateZoom();
}

export function updateZoom(): void {
  zoomInput.value = String(Math.round(state.zoom * 100));
}

// Set the zoom level while keeping the canvas point (cx, cy) fixed on screen.
export function zoomAt(newZoom: number, cx: number, cy: number): void {
  const zoom = Math.min(Math.max(newZoom, ZOOM_MIN), ZOOM_MAX);
  state.pan.x = cx - (cx - state.pan.x) * (zoom / state.zoom);
  state.pan.y = cy - (cy - state.pan.y) * (zoom / state.zoom);
  state.zoom = zoom;
  state.fitted = false;
  clampPan();
  updateZoom();
  redraw();
}

function zoomAtCenter(newZoom: number): void {
  zoomAt(newZoom, canvas.width / 2, canvas.height / 2);
}

export function zoomIn(): void {
  zoomAtCenter(state.zoom * ZOOM_BTN_IN);
}

export function zoomOut(): void {
  zoomAtCenter(state.zoom * ZOOM_BTN_OUT);
}

// Clamp pan so the image can't be dragged entirely off-screen: on each axis at
// least a margin of the image (or the viewport, whichever is smaller) stays
// visible, and an image smaller than the viewport stays fully inside it.
export function clampPan(): void {
  if (!state.imgEl) return;
  state.pan.x = clampAxis(state.pan.x, wrap.clientWidth, state.imgWidth * state.zoom);
  state.pan.y = clampAxis(state.pan.y, wrap.clientHeight, state.imgHeight * state.zoom);
}

function clampAxis(pan: number, view: number, size: number): number {
  const margin = Math.min(view, size) * PAN_MARGIN_RATIO;
  if (size > view) return Math.min(margin, Math.max(view - size - margin, pan));
  if (view - size <= 2 * margin) return (view - size) / 2;
  return Math.max(margin, Math.min(view - size - margin, pan));
}

function applyZoomInput(): void {
  const raw = zoomInput.value.trim();
  const value = Number(raw);
  if (!raw || !Number.isFinite(value)) return updateZoom();
  zoomAtCenter(value / 100);
}

byId("zoom-in-btn").addEventListener("click", zoomIn);
byId("zoom-out-btn").addEventListener("click", zoomOut);
byId("zoom-fit-btn").addEventListener("click", () => {
  fitImage();
  redraw();
});
zoomInput.addEventListener("blur", applyZoomInput);
zoomInput.addEventListener("keydown", (e) => {
  if (e.key === "Enter") {
    applyZoomInput();
    zoomInput.blur();
  } else if (e.key === "Escape") {
    updateZoom();
    zoomInput.blur();
  }
});
new ResizeObserver(resizeCanvas).observe(wrap);
