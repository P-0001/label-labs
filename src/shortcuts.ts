import { state } from "./core/state.js";
import { byId, openModal } from "./core/ui.js";
import { closeTopmostOverlay } from "./core/overlays.js";
import { wrap, fitImage, zoomIn, zoomOut } from "./canvas/view.js";
import { redraw } from "./canvas/draw.js";
import { setTool, cancelDrawing, finishPose } from "./canvas/input.js";
import { renderLabelList } from "./labels/panel.js";
import { deleteLabel, undo, saveLabels, pasteCarryForward } from "./labels/store.js";
import { selectClass } from "./classes/panel.js";
import { navigate } from "./images/list.js";
import { deleteImage } from "./folder/actions.js";
import type { Tool } from "./core/types.js";

const TOOL_KEYS: Record<string, Tool> = { b: "bbox", p: "pose", m: "pan" };

// D, Delete and Backspace remove the selected box, or the whole image (after
// a confirmation) when no box is selected.
function deleteSelection() {
  if (state.selectedLabel >= 0) deleteLabel();
  else if (state.currentIdx >= 0) deleteImage(state.currentIdx);
}

function fitToView() {
  fitImage();
  redraw();
}

// With Ctrl (or Cmd).
const CTRL_KEYS: Record<string, () => unknown> = {
  e: () => byId("export-btn").click(),
  z: undo,
  s: saveLabels,
  v: pasteCarryForward,
};

// Without any modifier, so s and v never fire together with Ctrl+S / Ctrl+V.
// "=" and "_" are the unshifted/shifted twins of "+" and "-".
const PLAIN_KEYS: Record<string, () => unknown> = {
  a: () => navigate(-1),
  s: () => navigate(1),
  d: deleteSelection,
  f: fitToView,
  v: pasteCarryForward,
  "+": zoomIn,
  "=": zoomIn,
  "-": zoomOut,
  _: zoomOut,
};

// Physical keys for letters and digits, so shortcuts follow the key position
// on any keyboard layout.
function keyChar(e: KeyboardEvent) {
  if (/^Key[A-Z]$/.test(e.code)) return e.code.slice(3).toLowerCase();
  if (/^Digit[1-9]$/.test(e.code)) return e.code.slice(5);
  if (/^Numpad[1-9]$/.test(e.code)) return e.code.slice(6);
  return (e.key || "").toLowerCase();
}

// Off while typing, during the tutorial or a renumber, and under a modal,
// where D/Delete would delete the image behind it and arrows would navigate.
function shortcutsActive(e: KeyboardEvent) {
  const target = e.target instanceof window.Element ? e.target : null;
  // Toolbar clicks retain focus. Keep native activation/navigation keys with
  // buttons while letting tool and file shortcuts reach the app.
  const nativeControlKey = [
    " ",
    "Enter",
    "ArrowLeft",
    "ArrowRight",
    "ArrowUp",
    "ArrowDown",
    "Home",
    "End",
  ].includes(e.key);
  return (
    byId("tutorial-pop").classList.contains("hidden") &&
    !state.reindexing &&
    !target?.closest("input, textarea, select, [contenteditable]:not([contenteditable='false'])") &&
    !(nativeControlKey && target?.closest("button, a[href], [role='button']")) &&
    !document.querySelector(".modal-backdrop.open")
  );
}

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && closeTopmostOverlay()) {
    e.preventDefault();
    return;
  }
  if (!shortcutsActive(e)) return;
  const key = keyChar(e);
  const ctrl = e.ctrlKey || e.metaKey;

  if (e.code === "Space") {
    e.preventDefault();
    state.spaceDown = true;
    wrap.classList.add("tool-pan");
  }
  if (!ctrl && !e.altKey) {
    if (TOOL_KEYS[key]) setTool(TOOL_KEYS[key]);
    if (/^[1-9]$/.test(key)) selectClass(Number(key) - 1); // 1 → class 0
  }
  if (e.key === "?") {
    e.preventDefault();
    openModal("shortcuts-modal");
  }
  if (e.key === "Escape") {
    cancelDrawing();
    state.selectedLabel = -1;
    renderLabelList();
    redraw();
  }
  if (e.key === "Enter" && state.tool === "pose" && state.poseBox?.end) finishPose();
  if (e.key === "Delete" || e.key === "Backspace") {
    e.preventDefault();
    deleteSelection();
  }
  if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
    e.preventDefault();
    navigate(e.key === "ArrowLeft" ? -1 : 1);
  }

  const action = ctrl ? CTRL_KEYS[key] : e.altKey ? null : PLAIN_KEYS[key];
  if (action) {
    e.preventDefault();
    action();
  }
});

document.addEventListener("keyup", (e) => {
  if (e.code !== "Space") return;
  state.spaceDown = false;
  if (state.tool !== "pan") wrap.classList.remove("tool-pan");
});

window.addEventListener("blur", () => {
  state.spaceDown = false;
  if (state.tool !== "pan") wrap.classList.remove("tool-pan");
});
