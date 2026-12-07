import { rlog, errorText, errorMessage } from "../core/log.js";
import { state, MAX_HISTORY, SAVE_DEBOUNCE_MS, SAVED_INDICATOR_MS } from "../core/state.js";
import { byId, toast, plural, isModalOpen } from "../core/ui.js";
import type { ImageEntry, Label, LoadCompletion, SaveTimer } from "../core/types.js";
import { clampLabel } from "../canvas/geometry.js";
import { fitImage } from "../canvas/view.js";
import { redraw } from "../canvas/draw.js";
import { renderLabelList } from "./panel.js";
import { refreshStatsDisplay } from "../settings/panel.js";
import { setActiveImageItem, updateImageStatus, updateNavBar } from "../images/list.js";
import { saveSession } from "../folder/session.js";

export function saveHistory(): void {
  state.history.push(JSON.stringify(state.labels));
  if (state.history.length > MAX_HISTORY) state.history.shift();
}

// Call after any user edit to state.labels.
export function labelsEdited(): void {
  renderLabelList();
  redraw();
  triggerSave();
}

export function undo(): void {
  const snapshot = state.history.pop();
  if (snapshot === undefined) return;
  state.labels = JSON.parse(snapshot);
  state.selectedLabel = -1;
  labelsEdited();
}

export function deleteLabel(index = state.selectedLabel): void {
  if (state.reindexing || index < 0 || index >= state.labels.length) return;
  saveHistory();
  state.labels.splice(index, 1);
  if (index === state.selectedLabel) state.selectedLabel = -1;
  else if (index < state.selectedLabel) state.selectedLabel--;
  labelsEdited();
}

// Forget the image on the canvas and its labels, e.g. after it was deleted.
// loadedIdx = -1 also makes the labels ineligible for autosave.
export function unloadImage(): void {
  // Cancel any decode still in flight: it belongs to the image being forgotten
  // (a folder switch or delete) and must not land afterwards.
  state.loadToken++;
  state.loadCompletion?.(false);
  state.loadCompletion = null;
  if (pendingImg) {
    pendingImg.src = "";
    pendingImg = null;
  }
  state.loadedIdx = -1;
  state.imgEl = null;
  state.labels = [];
  state.selectedLabel = -1;
  state.history = [];
  renderLabelList();
  redraw();
}

// Copy a label in image-space coordinates, so it survives the switch to an
// image whose pixel dimensions may differ.
function cloneLabel(a: Label): Label {
  const { class_id, x1, y1, x2, y2 } = a;
  if (a.type === "pose") {
    const keypoints = Array.isArray(a.keypoints) ? a.keypoints : [];
    return {
      type: "pose",
      class_id,
      x1,
      y1,
      x2,
      y2,
      keypoints: keypoints.map((k) => ({ x: k.x, y: k.y, v: k.v })),
    };
  }
  return { type: "bbox", class_id, x1, y1, x2, y2 };
}

// Paste every box from the image the user just left onto the current one,
// clamped to its bounds. Appends rather than replaces, so AI predictions or
// boxes already drawn here survive. The last pasted box is selected for quick
// nudging.
export function pasteCarryForward(): void {
  if (state.reindexing) return;
  if (state.currentIdx < 0) {
    toast("Open an image first", "error");
    return;
  }
  if (!state.carryForward?.length) {
    toast("No boxes from a previous image yet", "error");
    return;
  }
  const pasted = state.carryForward
    .map((src) => clampLabel(cloneLabel(src), state.imgWidth, state.imgHeight))
    .filter(({ x1, y1, x2, y2 }) => Math.abs(x2 - x1) >= 2 && Math.abs(y2 - y1) >= 2);
  if (!pasted.length) {
    toast("Those boxes do not fit this image", "error");
    return;
  }
  saveHistory();
  state.labels.push(...pasted);
  state.selectedLabel = state.labels.length - 1;
  labelsEdited();
  toast(`Carried ${plural(pasted.length, "box", "boxes")} from the previous image`);
}

// Counting the view is cheap; reading the totals back is a second call whose
// only consumer is the settings modal, so only do it while that's on screen.
function countView(): void {
  window.api.stats
    .increment({ viewed: 1 })
    .then(() => {
      if (isModalOpen("settings-modal")) refreshStatsDisplay();
    })
    .catch(() => {});
}

// The image element still decoding for the latest loadImage, if any.
let pendingImg: HTMLImageElement | null = null;

// Show image idx and read its labels. Resolves true once this image's labels
// are on the canvas, false if the load failed or a newer load superseded it.
export async function loadImage(idx: number): Promise<boolean> {
  rlog.debug("RENDERER", `loadImage idx=${idx} name=${state.images[idx]?.name ?? "?"}`);
  // Flush the outgoing image first. A debounced save that fired after the
  // switch would write the old labels into the new image's .txt.
  clearTimeout(state.saveTimer ?? undefined);
  await saveLabels();
  if (state.loadedIdx >= 0 && state.loadedIdx !== idx && state.labels.length) {
    state.carryForward = state.labels.map(cloneLabel);
  }
  state.currentIdx = idx;
  state.loadCompletion?.(false);
  const token = ++state.loadToken; // any older in-flight load is now stale
  // Abort the superseded decode: holding an arrow key would otherwise pile up
  // full-resolution frames in flight. Only after the token bump — the empty
  // src fires an error event, and that must land as stale, not as a failed
  // load. Never clear state.imgEl's src: the canvas draws from it.
  if (pendingImg && pendingImg !== state.imgEl) {
    pendingImg.src = "";
    pendingImg = null;
  }
  state.selectedLabel = -1;
  state.history = [];
  const img = state.images[idx];
  byId("st-file").textContent = img.name;
  saveSession();
  countView();

  let complete: LoadCompletion = () => {};
  const completion = new Promise<boolean>((resolve) => (complete = resolve));
  state.loadCompletion = complete;
  const finish = (ok: boolean): void => {
    if (state.loadCompletion === complete) state.loadCompletion = null;
    complete(ok);
  };

  const el = new Image();
  el.onload = async () => {
    if (el === pendingImg) pendingImg = null;
    if (token !== state.loadToken) return finish(false);
    state.imgEl = el;
    state.imgWidth = el.naturalWidth;
    state.imgHeight = el.naturalHeight;
    byId("st-size").textContent = `${state.imgWidth}×${state.imgHeight}`;
    try {
      const data = await window.api.labels.read(img.name, state.imgWidth, state.imgHeight);
      if (token !== state.loadToken) return finish(false); // superseded while reading the .txt
      state.labels = (data.labels || []).map((a) => clampLabel(a, state.imgWidth, state.imgHeight));
      state.loadedIdx = idx; // state now owns THIS image's labels and dimensions
      state.savedSnapshot = labelsSnapshot(); // baseline: this is what's on disk
      fitImage();
      renderLabelList();
      redraw();
      hideSavedIndicator();
      finish(true);
    } catch (e) {
      rlog.error("RENDERER", `Failed to load labels for ${img.name}: ${errorMessage(e) ?? e}`);
      toast("Failed to load labels", "error");
      if (token === state.loadToken) unloadImage();
      finish(false);
    }
  };
  el.onerror = () => {
    if (el === pendingImg) pendingImg = null;
    if (token !== state.loadToken) return finish(false);
    rlog.error("RENDERER", `Failed to load image: ${img.name}`);
    toast(`Failed to load image: ${img.name}`, "error");
    unloadImage();
    finish(false);
  };
  pendingImg = el;
  el.src = window.api.imageUrl(img.name);
  // Warm the backend's image cache around this index. A miss only means the
  // next image is read from disk.
  window.api.folder.prefetch(idx).catch(() => {});
  setActiveImageItem(idx);
  updateNavBar();
  return completion;
}

// Comparing serialized labels is microseconds and, unlike a dirty flag, can't
// be defeated by a mutation site that forgets to set it. A false mismatch only
// costs a redundant save.
function labelsSnapshot(): string {
  return JSON.stringify(state.labels);
}

export function triggerSave(): void {
  clearTimeout(state.saveTimer ?? undefined);
  state.saveTimer = setTimeout(saveLabels, SAVE_DEBOUNCE_MS);
}

// Save the loaded image's labels if they changed. Resolves false on failure.
export async function saveLabels(): Promise<boolean> {
  if (state.savePromise) {
    await state.savePromise;
    // Edits made while the previous request was in flight still need saving.
    if (state.loadedIdx >= 0 && labelsSnapshot() !== state.savedSnapshot) return saveLabels();
    return true;
  }
  // Save to the image the labels ACTUALLY belong to (the last fully loaded
  // one), not currentIdx: during fast navigation currentIdx can already point
  // at the next image while state.labels still holds the previous one's.
  const i = state.loadedIdx;
  const img = state.images[i];
  if (i < 0 || !img) return true;
  // Unchanged since load or the last save: don't write. loadImage() awaits
  // this on every navigation, and an unconditional write would also create
  // an empty .txt for every image the user merely looked at, silently
  // reclassifying untouched images as Background.
  const snap = labelsSnapshot();
  if (snap === state.savedSnapshot) return true;
  // Capture the owner, the data and the dimensions: a reindex or navigation can
  // change shared state while the request is in flight.
  const labels: Label[] = JSON.parse(snap);
  const width = state.imgWidth;
  const height = state.imgHeight;
  const request = writeLabels(i, img, labels, snap, width, height);
  state.savePromise = request;
  try {
    return await request;
  } finally {
    if (state.savePromise === request) state.savePromise = null;
  }
}

async function writeLabels(
  i: number,
  img: ImageEntry,
  labels: Label[],
  snap: string,
  width: number,
  height: number,
): Promise<boolean> {
  try {
    await window.api.labels.save(img.name, labels, width, height);
  } catch (e) {
    rlog.error("LABELS", `Save failed for ${img.name}: ${errorText(e)}`);
    toast(String(errorMessage(e) || "Save failed"), "error");
    return false;
  }
  if (state.loadedIdx === i && state.images[i] === img) state.savedSnapshot = snap;
  img.has_txt = true;
  img.label_count = labels.length;
  img.class_ids = [...new Set(labels.map((a) => a.class_id))].sort((a, b) => a - b);
  showSavedIndicator(img.name);
  updateImageStatus(i);
  return true;
}

let savedIndicatorTimer: SaveTimer | undefined;

function showSavedIndicator(filename: string): void {
  const el = byId("saved-indicator");
  byId("saved-file").textContent = filename.replace(/\.[^.]+$/, ".txt");
  el.style.display = "flex";
  clearTimeout(savedIndicatorTimer);
  savedIndicatorTimer = setTimeout(() => (el.style.display = "none"), SAVED_INDICATOR_MS);
}

function hideSavedIndicator(): void {
  byId("saved-indicator").style.display = "none";
}
