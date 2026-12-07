import { rlog, errorMessage } from "../core/log.js";
import type { ProjectClass } from "../core/types.js";
import { state } from "../core/state.js";
import {
  byId,
  formatNumber,
  icon,
  escapeHtml,
  toast,
  confirmDialog,
  busyWithAutoLabel,
} from "../core/ui.js";
import { nextUnusedClassColor } from "./palette.js";
import { loadImage, saveLabels, unloadImage } from "../labels/store.js";
import { renderLabelList } from "../labels/panel.js";
import { redraw } from "../canvas/draw.js";
import { resetImageFilters, syncClassFilterToClasses } from "../images/list.js";
import {
  refreshFolderState,
  showProjectLoading,
  updateProjectLoading,
  hideProjectLoading,
} from "../folder/open.js";

// classes.json writes are chained so an older list can never land last.
let classesSavePromise: Promise<unknown> = Promise.resolve();

export async function saveClasses(): Promise<boolean> {
  const request = classesSavePromise.then(() => window.api.classes.save([...state.classes]));
  classesSavePromise = request.catch(() => {});
  try {
    await request;
    return true;
  } catch (e) {
    rlog.error("CLASSES", `Saving classes failed: ${errorMessage(e) ?? e}`);
    toast(String(errorMessage(e) || "Failed to save classes"), "error");
    return false;
  }
}

function isNameTaken(name: string, exceptIndex = -1): boolean {
  const lower = name.toLowerCase();
  return state.classes.some((c, j) => j !== exceptIndex && (c.name || "").toLowerCase() === lower);
}

// Class names and colours show on the canvas and in the label list too.
function classesEdited(): void {
  saveClasses();
  renderClassList();
  renderLabelList();
  redraw();
}

export function selectClass(i: number): void {
  if (!state.classes[i]) return;
  state.selectedClass = i;
  renderClassList();
}

// Point the "new class" colour picker at the next unused colour so every
// class is easy to tell apart without the user choosing one.
export function suggestNextClassColor(): void {
  byId<HTMLInputElement>("new-class-color").value = nextUnusedClassColor();
}

function addClass(): void {
  if (state.reindexing) return;
  const input = byId<HTMLInputElement>("new-class-input");
  const name = input.value.trim();
  if (!name) return;
  if (isNameTaken(name)) {
    toast("Class already exists", "error");
    return;
  }
  state.classes.push({ name, color: byId<HTMLInputElement>("new-class-color").value });
  state.selectedClass = state.classes.length - 1;
  input.value = "";
  renderClassList();
  saveClasses();
  suggestNextClassColor();
}

function classItemHtml(c: ProjectClass, i: number): string {
  const color = escapeHtml(c.color);
  return `
    <span class="class-color" title="Click to change color" style="background:${color};"></span>
    <span class="class-name">${escapeHtml(c.name)}</span>
    <span class="class-id-badge">id ${i}</span>
    <button type="button" class="class-edit row-action" title="Rename class" aria-label="Rename ${escapeHtml(c.name)}">${icon("edit")}</button>
    <button type="button" class="class-del row-action" title="Delete class" aria-label="Delete ${escapeHtml(c.name)} class">${icon("trash")}</button>
  `;
}

export function renderClassList(): void {
  const list = byId("class-list");
  list.innerHTML = "";
  state.classes.forEach((c, i) => {
    const el = document.createElement("div");
    el.className = `class-item${i === state.selectedClass ? " selected" : ""}`;
    el.innerHTML = classItemHtml(c, i);
    el.onclick = ({ target }) => {
      if (!(target instanceof window.Element)) return;
      if (target.tagName === "INPUT") return; // mid-rename
      if (target.closest(".class-color")) pickClassColor(i);
      else if (target.closest(".class-edit")) renameClass(i, el.querySelector(".class-name"));
      else if (target.closest(".class-del")) deleteClass(i, c.name);
      else selectClass(i);
    };
    list.appendChild(el);
  });
  byId("classes-count").textContent = formatNumber(state.classes.length);
  syncClassFilterToClasses();
}

// Open a native colour picker without showing the input itself.
function pickClassColor(i: number): void {
  const picker = document.createElement("input");
  picker.type = "color";
  picker.value = state.classes[i].color;
  picker.style.cssText = "position:absolute;opacity:0;pointer-events:none";
  document.body.appendChild(picker);
  picker.addEventListener("change", () => {
    picker.remove();
    if (state.reindexing) return;
    state.classes[i].color = picker.value;
    classesEdited();
  });
  picker.addEventListener("blur", () => picker.remove());
  picker.click();
}

// Swap the name for a text input: Enter or blur commits, Escape cancels.
function renameClass(i: number, nameEl: Element | null): void {
  if (state.reindexing || !nameEl || !state.classes[i]) return;
  const input = document.createElement("input");
  input.type = "text";
  input.className = "class-rename-input";
  input.value = state.classes[i].name;
  input.maxLength = 32;
  input.addEventListener("click", (e) => e.stopPropagation());
  input.addEventListener("mousedown", (e) => e.stopPropagation());
  nameEl.replaceWith(input);
  input.focus();
  input.select();

  let done = false;
  const finish = (commit: boolean): void => {
    if (done) return;
    done = true;
    const name = input.value.trim();
    if (commit && isNameTaken(name, i)) {
      toast("Class name already exists", "error");
    } else if (commit && name) {
      state.classes[i].name = name;
      classesEdited();
      return;
    }
    renderClassList();
  };
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" || e.key === "Escape") {
      e.preventDefault();
      finish(e.key === "Enter");
    }
  });
  input.addEventListener("blur", () => finish(true));
}

// A class id IS its position in classes.json, so deleting one shifts every
// class above it down a slot. The .txt labels don't follow on their own:
// without the renumber pass, every label above the deleted id silently points
// at the wrong class.

export async function deleteClass(i: number, name: string): Promise<void> {
  const answer = await confirmDialog({
    title: "Delete class",
    message:
      `Delete class "${name}" (id ${i})?\n\n` +
      "Labels using this class are deleted from every .txt in this folder.\n\n" +
      "With renumbering on, the classes above it shift down to close the gap " +
      `(id ${i + 1} becomes id ${i}, and so on) so your labels keep matching the class list. ` +
      "Turn it off only if another tool already owns these class ids.\n\n" +
      "Either way this cannot be undone.",
    ok: "Delete class",
    danger: true,
    check: { label: "Renumber the remaining classes and their labels", checked: true },
  });
  if (!answer.ok || state.reindexing || busyWithAutoLabel()) return;
  if (answer.checked && state.currentFolder) await deleteClassAndRenumber(i);
  else await deleteClassOnly(i);
}

function removeClassAt(i: number): void {
  state.classes.splice(i, 1);
  if (state.selectedClass >= state.classes.length) {
    state.selectedClass = Math.max(0, state.classes.length - 1);
  }
  renderClassList();
}

async function deleteClassOnly(i: number): Promise<void> {
  const previous = [...state.classes];
  removeClassAt(i);
  if (!(await saveClasses())) {
    state.classes = previous;
    renderClassList();
    return;
  }
  suggestNextClassColor();
}

// Rewrites every .txt in the folder, so edits stay locked (state.reindexing)
// until the folder listing and the current image have been reloaded.
async function deleteClassAndRenumber(i: number): Promise<void> {
  const previous = [...state.classes];
  let unsubscribe = () => {};
  state.reindexing = true;
  try {
    clearTimeout(state.saveTimer ?? undefined);
    showProjectLoading(state.currentFolder ?? "");
    unsubscribe = window.api.folder.onProgress(({ done, total }) =>
      updateProjectLoading(done, total, "Renumbering labels"),
    );
    if (!(await saveLabels())) return;

    removeClassAt(i);
    await classesSavePromise;
    const result = (await window.api.classes.delete(i, state.classes)) || {};
    suggestNextClassColor();
    rlog.info("CLASSES", `Reindexed after deleting class ${i}: ${JSON.stringify(result)}`);
    toast(`Removed ${result.removed} labels · renumbered ${result.files} files`, "success");

    // The labels in memory still carry the old class ids: keep them from
    // autosaving, and reload the image from disk below. The class filter holds
    // ids too, and they now name different classes.
    state.loadedIdx = -1;
    state.savedSnapshot = null;
    resetImageFilters();
    // The renumbered list must survive the refresh: it is what the rewritten
    // label files now match.
    const renumbered = state.classes;
    await refreshFolderState();
    state.classes = renumbered;
    renderClassList();
    if (state.currentIdx >= 0 && !(await loadImage(state.currentIdx))) {
      toast("Reindexed labels could not be loaded", "error");
    }
  } catch (e) {
    state.classes = previous;
    renderClassList();
    if (state.loadedIdx < 0) unloadImage();
    rlog.error("CLASSES", `Class deletion failed: ${errorMessage(e) ?? e}`);
    toast(String(errorMessage(e) || "Class deletion failed"), "error");
  } finally {
    unsubscribe();
    hideProjectLoading();
    state.reindexing = false;
  }
}

byId("add-class-btn").onclick = addClass;
byId("new-class-input").addEventListener("keydown", (e) => {
  if (e.key === "Enter") addClass();
});
