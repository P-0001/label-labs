import { rlog, errorText, errorMessage } from "../core/log.js";
import { state } from "../core/state.js";
import { byId, toast, confirmDialog, busyWithAutoLabel } from "../core/ui.js";
import { redraw } from "../canvas/draw.js";
import { setCanvasEmpty } from "../canvas/view.js";
import { renderLabelList } from "../labels/panel.js";
import { loadImage, unloadImage } from "../labels/store.js";
import {
  forgetThumbnail,
  nextFilteredIndex,
  removeImageRow,
  updateNavBar,
} from "../images/list.js";
import { refreshFolderState } from "./open.js";

// Deletes every .txt and the .ll_meta folder. There is no undo and no trash,
// so the confirm button stays disabled until the acknowledgement is ticked.
byId("clear-labels-btn").onclick = async () => {
  const folder = state.currentFolder;
  if (!folder || busyWithAutoLabel()) return;
  const answer = await confirmDialog({
    title: "Delete all labels",
    message:
      `Permanently delete every label in this folder?\n\n${folder}\n\n` +
      "Every .txt label file here is erased; your images are kept. " +
      "This CANNOT be undone — the files do not go to the Recycle Bin.\n\n" +
      "Export your dataset first if you might need these labels.",
    ok: "Delete all labels",
    danger: true,
    check: { label: "I understand this cannot be undone", required: true },
  });
  if (!answer.ok) {
    toast("Cancelled — nothing was deleted", "info");
    return;
  }
  if (busyWithAutoLabel()) return;
  rlog.warn("LABELS", `Clearing all labels in ${folder}`);
  // A pending debounced save would rewrite the current image's .txt right
  // after the wipe.
  if (state.saveTimer !== null) clearTimeout(state.saveTimer);
  try {
    const { deleted } = await window.api.labels.clearAll();
    // The boxes on screen are gone from disk. loadedIdx = -1 keeps the flush
    // in loadImage from writing them back; reloading re-baselines the image.
    state.loadedIdx = -1;
    state.labels = [];
    state.selectedLabel = -1;
    state.history = [];
    redraw();
    renderLabelList();
    await refreshFolderState();
    if (state.currentIdx >= 0) loadImage(state.currentIdx);
    toast(`Deleted ${deleted} label files`, "success");
  } catch (e) {
    rlog.error("LABELS", `Clear all labels failed: ${errorText(e)}`);
    toast(errorMessage(e) ?? "Could not delete labels", "error");
  }
};

export async function deleteImage(idx: number) {
  const img = state.images[idx];
  if (!img || busyWithAutoLabel()) return;
  const answer = await confirmDialog({
    title: "Delete image",
    message: `Delete "${img.name}"?\n\nThe image and its .txt label file are removed from the folder.`,
    ok: "Delete",
    danger: true,
  });
  if (!answer.ok || busyWithAutoLabel()) return;
  rlog.info("FOLDER", `Deleting image: ${img.name}`);
  try {
    await window.api.folder.deleteImage(img.name);
  } catch (e) {
    rlog.error("FOLDER", `Failed to delete image ${img.name}: ${errorMessage(e) ?? String(e)}`);
    toast(errorMessage(e) || "Delete failed", "error");
    return;
  }
  forgetThumbnail(img.name);
  state.images.splice(idx, 1);
  // Keep loadedIdx pointing at the same image so saves still target the
  // right .txt; if the loaded image itself is gone, nothing may save to it.
  if (state.loadedIdx === idx) state.loadedIdx = -1;
  else if (state.loadedIdx > idx) state.loadedIdx--;
  // Rows must be renumbered before loadImage below looks up the new row.
  removeImageRow(idx);
  if (idx === state.currentIdx) {
    state.currentIdx = -1;
    unloadImage();
    byId("st-file").textContent = "No file";
    if (state.images.length) {
      // Stay inside the filtered section: the first visible image at or after
      // the deleted slot, else the nearest one before it, else that slot.
      const at = Math.min(idx, state.images.length - 1);
      const after = nextFilteredIndex(at - 1, 1);
      const before = after < 0 ? nextFilteredIndex(at, -1) : -1;
      loadImage(after >= 0 ? after : before >= 0 ? before : at);
    } else {
      setCanvasEmpty(true);
    }
  } else if (idx < state.currentIdx) {
    state.currentIdx--;
  }
  updateNavBar();
  toast(`Deleted ${img.name}`);
}
