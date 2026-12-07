import { rlog, errorText, errorMessage } from "../core/log.js";
import { state, DEFAULT_CLASS } from "../core/state.js";
import {
  byId,
  formatNumber,
  toast,
  confirmDialog,
  busyWithAutoLabel,
  whileSubscribed,
} from "../core/ui.js";
import { setCanvasEmpty } from "../canvas/view.js";
import { renderClassList, suggestNextClassColor } from "../classes/panel.js";
import { loadImage, saveLabels, unloadImage } from "../labels/store.js";
import {
  clearThumbnails,
  renderImageList,
  resetImageFilters,
  updateNavBar,
} from "../images/list.js";
import type { FolderOpenResult } from "../bindings/labellabs-backend/internal/api/models.js";
import type { JournalEntry } from "../bindings/labellabs-backend/internal/folder/models.js";
import { forgetSession, pushRecentFolder, saveSession } from "./session.js";

// Actions on the folder the backend has open; disabled while none is.
const FOLDER_ACTIONS = ["clear-labels-btn", "auto-label-btn", "export-btn", "project-tools-btn"];

function setFolderActionsEnabled(enabled: boolean) {
  const actions = FOLDER_ACTIONS;
  for (const id of actions) byId<HTMLButtonElement>(id).disabled = !enabled;
  // Keeps the native menu's folder items in step; the menu works without it.
  try {
    Promise.resolve(window.api.app.setFolderOpen?.(enabled)).catch(() => {});
  } catch {
    // Missing binding.
  }
}

// Folder basename, trailing separators ignored ("C:\a\ds\" → "ds").
function baseName(folderPath: string | null | undefined) {
  return folderPath
    ? (folderPath
        .replace(/[\\/]+$/, "")
        .split(/[\\/]/)
        .pop() ?? "")
    : "";
}

// The dataset name shown next to "Images" in the panel header.
function setDatasetName(folderPath: string) {
  const el = byId("dataset-name");
  el.textContent = baseName(folderPath);
  el.title = folderPath || "";
}

// Whole-folder work reports progress in the status bar rather than a modal
// overlay, so the rest of the window stays usable while a big folder is read.

export function showProjectLoading(folderPath: string) {
  const name = baseName(folderPath);
  byId("st-loading-text").textContent = name ? `Loading ${name}…` : "Loading project…";
  byId("st-loading-fill").style.width = "0%";
  byId("st-loading").classList.remove("hidden");
}

export function updateProjectLoading(done: number, total: number, verb = "Reading images") {
  const text = total > 0 ? `${verb}… ${formatNumber(done)}/${formatNumber(total)}` : `${verb}…`;
  byId("st-loading-text").textContent = text;
  byId("st-loading-fill").style.width = total > 0 ? `${((done / total) * 100).toFixed(0)}%` : "0%";
  // The status bar is easy to miss; mirror progress into the image list,
  // which is where the user is already looking while a folder opens.
  const placeholder = document.querySelector("#image-list .empty-state");
  if (placeholder) placeholder.textContent = text;
}

export function hideProjectLoading() {
  byId("st-loading").classList.add("hidden");
}

export async function openFolder(
  folderPath: string,
  { startImage = null, quiet = false }: { startImage?: string | null; quiet?: boolean } = {},
) {
  if (state.reindexing) {
    toast("Wait for class renumbering to finish", "error");
    return;
  }
  rlog.info("FOLDER", `Opening folder: ${folderPath}`);
  // A pending debounced save must not fire against the new folder's images:
  // flush the outgoing image while state still points at it.
  if (state.saveTimer !== null) clearTimeout(state.saveTimer);
  await saveLabels();
  if (busyWithAutoLabel()) return;

  showProjectLoading(folderPath);
  clearForFolderSwitch();
  try {
    const data = await whileSubscribed(
      window.api.folder.onProgress(({ done, total }) => updateProjectLoading(done, total)),
      () => window.api.folder.open(folderPath),
    );
    await showFolder(data);
    if (data.recovered?.length) await offerRecovery(data.recovered);
    if (state.images.length) loadImage(startIndex(startImage));
    pushRecentFolder(data.folder);
    saveSession();
    if (!quiet) toast(`Loaded ${formatNumber(data.count)} images`, "success");
  } catch (e) {
    rlog.error("FOLDER", `Failed to open folder ${folderPath}: ${errorText(e)}`);
    renderImageList(); // drop the "Loading images…" placeholder
    // A restored session whose folder no longer exists is forgotten silently.
    if (quiet) forgetSession();
    else toast(errorMessage(e) ?? "Could not open folder", "error");
  } finally {
    hideProjectLoading();
  }
}

// Tear down the outgoing folder's view before the new listing arrives. The
// backend has already switched folders, so clicking an old row would read a
// file from the wrong folder, and drawing on the stale canvas would be
// discarded. Called after the outgoing image's save has been flushed.
function clearForFolderSwitch() {
  state.images = [];
  state.visible = [];
  state.rendered = 0;
  state.currentIdx = -1;
  unloadImage();
  clearThumbnails();
  byId("image-list").innerHTML = '<div class="empty-state">Loading images…</div>';
  setDatasetName("");
  byId("st-file").textContent = "No file";
  byId("st-size").textContent = "—";
  setCanvasEmpty(true);
  setFolderActionsEnabled(false);
  updateNavBar();
}

async function showFolder(data: FolderOpenResult) {
  state.images = data.images;
  state.currentFolder = data.folder;
  state.carryForward = null;
  setDatasetName(data.folder);
  setCanvasEmpty(false);

  const { classes } = await window.api.classes.load();
  state.classes = classes.length ? classes : [{ ...DEFAULT_CLASS }];
  suggestNextClassColor();
  resetImageFilters();
  renderImageList();
  renderClassList();
  setFolderActionsEnabled(true);
}

function startIndex(imageName: string | null) {
  return Math.max(
    0,
    state.images.findIndex((img) => img.name === imageName),
  );
}

// The crash journal holds edits the previous run never saved. Never apply
// them silently: the folder may have been changed in another tool since.
async function offerRecovery(recovered: JournalEntry[]) {
  const answer = await confirmDialog({
    title: "Recover unsaved labels?",
    message: `Unsaved labels were recovered for ${formatNumber(recovered.length)} image(s) after the previous crash. Apply them?`,
    ok: "Recover",
  });
  if (!answer.ok) return;
  try {
    const items = recovered.map((entry) => ({
      image_name: entry.img,
      labels: entry.labels,
      image_width: entry.w,
      image_height: entry.h,
    }));
    await window.api.labels.saveBatch(items, "replace");
    toast("Recovered labels", "success");
  } catch (e) {
    toast(`Recovery failed: ${errorMessage(e) || "unknown error"}`, "error");
  }
  try {
    await refreshFolderState();
  } catch (e) {
    toast(`Could not refresh recovered labels: ${errorMessage(e) || "unknown error"}`, "error");
  }
}

// Re-read the listing after a folder-wide change on disk.
export async function refreshFolderState() {
  if (!state.images.length) return;
  const data = await window.api.folder.refresh();
  state.images = data.images;
  renderImageList();
}

byId("open-folder-btn").onclick = async () => {
  const picked = await window.api.folder.pick();
  if (picked) openFolder(picked);
};

// Drag and drop a folder, or any file inside one. The DOM never sees real
// paths; window.api.pathForFile pairs the drop with the host's drop event.
let dragDepth = 0;

function draggingFiles(e: DragEvent) {
  return [...(e.dataTransfer?.types || [])].includes("Files");
}

window.addEventListener("dragenter", (e) => {
  if (!draggingFiles(e)) return;
  dragDepth++;
  document.body.classList.add("dragging");
});
window.addEventListener("dragleave", () => {
  dragDepth = Math.max(0, dragDepth - 1);
  if (dragDepth === 0) document.body.classList.remove("dragging");
});
window.addEventListener("dragover", (e) => {
  if (!draggingFiles(e)) return;
  e.preventDefault();
  if (e.dataTransfer) e.dataTransfer.dropEffect = "copy";
});
window.addEventListener("drop", async (e) => {
  e.preventDefault();
  dragDepth = 0;
  document.body.classList.remove("dragging");
  const file = e.dataTransfer?.files[0];
  if (!file) return;
  const droppedPath = await window.api.pathForFile();
  if (!droppedPath) {
    toast("Could not read dropped path", "error");
    return;
  }
  try {
    const folderPath = await window.api.folder.resolveDrop(droppedPath);
    if (folderPath) openFolder(folderPath);
    else toast("Drop a folder of images", "error");
  } catch (err) {
    toast(errorMessage(err) || "Could not open dropped folder", "error");
  }
});
