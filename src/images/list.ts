import { rlog, errorMessage } from "../core/log.js";
import type { ImageEntry, ImageFilter } from "../core/types.js";
import { state } from "../core/state.js";
import { byId, formatNumber, icon, escapeHtml, plural } from "../core/ui.js";
import { loadImage } from "../labels/store.js";
import { deleteImage } from "../folder/actions.js";

const list = byId("image-list");
const searchInput = byId<HTMLInputElement>("image-search");
const classFilterBtn = byId("img-classfilter-btn");
const classFilterMenu = byId("img-classfilter-menu");

// Rows appended per batch. Building every row up front cost ~0.9 s of
// innerHTML parsing plus ~2.3 s of layout on a 10k-image folder (60k nodes,
// 10k lazy <img> registered at once), freezing the window on every folder
// open and filter change. Only what fits on screen is built; the rest is
// appended as the user scrolls.
const LIST_CHUNK = 120;
const THUMB_BATCH = 200; // must not exceed the backend's maxThumbBatch
type ImageStatus = "labeled" | "background" | "unlabeled";

const STATUS_TABS: ImageFilter[] = ["all", "labeled", "background", "unlabeled"];
const STATUS_NAMES: Record<ImageStatus, string> = {
  labeled: "Labeled",
  background: "Viewed",
  unlabeled: "Unlabeled",
};
const STATUS_DOTS: Record<ImageStatus, string> = {
  labeled: "saved",
  background: "bg",
  unlabeled: "",
};

// A row to load a thumbnail for: the image name and its index in state.images.
interface ThumbEntry {
  name: string;
  idx: number;
}

// Derived from the .txt: non-empty means labeled, empty is a saved
// "background" (negative) sample, and no .txt means untouched.
function imgStatus(img: ImageEntry): ImageStatus {
  if (!img.has_txt) return "unlabeled";
  return img.label_count > 0 ? "labeled" : "background";
}

function statusText(img: ImageEntry): string {
  const status = imgStatus(img);
  if (status === "labeled") return `${plural(img.label_count, "label")} · saved`;
  return status === "background" ? "background" : "empty";
}

function currentSearch(): string {
  return searchInput.value.toLowerCase();
}

// Everything except the status tab, so each tab's count reads as "click me
// and see this many".
function passesSearchAndClass(img: ImageEntry, search: string): boolean {
  if (search && !img.name.toLowerCase().includes(search)) return false;
  // OR across the selected classes: show the image if it has ANY of them.
  if (state.classFilter.size && !(img.class_ids || []).some((id) => state.classFilter.has(id))) {
    return false;
  }
  return true;
}

function matchesFilters(img: ImageEntry, search: string): boolean {
  return (
    passesSearchAndClass(img, search) &&
    (state.imgFilter === "all" || imgStatus(img) === state.imgFilter)
  );
}

// Whether the list shows a subset. The unfiltered paths stay as cheap as they
// were without filters.
function filtersActive(): boolean {
  return state.imgFilter !== "all" || state.classFilter.size > 0 || !!searchInput.value;
}

function updateFilterCounts(search: string): void {
  const counts: Record<ImageFilter, number> = { all: 0, labeled: 0, background: 0, unlabeled: 0 };
  const overall: Record<ImageStatus, number> = { labeled: 0, background: 0, unlabeled: 0 };
  for (const img of state.images) {
    const status = imgStatus(img);
    overall[status]++;
    if (!passesSearchAndClass(img, search)) continue;
    counts.all++;
    counts[status]++;
  }
  for (const tab of STATUS_TABS) byId(`ift-count-${tab}`).textContent = formatNumber(counts[tab]);

  const done = overall.labeled + overall.background;
  const pct = state.images.length ? Math.round((done / state.images.length) * 100) : 0;
  byId("prog-labelled").textContent = formatNumber(done);
  byId("prog-pct").textContent = `${pct}%`;
  byId("prog-fill").style.width = `${pct}%`;
  byId("pt-auto-sub").textContent = `YOLO model · ${formatNumber(overall.unlabeled)} unlabeled`;
  byId("pt-clear-sub").textContent =
    `Deletes ${formatNumber(overall.labeled)} .txt files in this folder`;
}

// Thumbnails arrive inline, a chunk at a time, and are kept here so
// re-rendering the list (every search keystroke, every filter change) costs
// nothing. Names are only unique within one folder, so a folder switch clears it.
// Bounded at THUMB_CACHE_MAX rows (~10 MB): an evicted row just re-fetches
// from the backend's disk cache when it scrolls back into view.
const THUMB_CACHE_MAX = 1500;
const thumbCache = new Map<string, string>();

export function clearThumbnails(): void {
  thumbCache.clear();
}

export function forgetThumbnail(name: string): void {
  thumbCache.delete(name);
}

export function thumbnailCacheSize(): number {
  return thumbCache.size;
}

// LRU bookkeeping: Map iteration is insertion-ordered, so delete-then-set is
// the whole mechanism. Exported so the cap can be tested without rendering
// 1500 rows.
export function cacheThumb(name: string, uri: string): void {
  thumbCache.delete(name);
  thumbCache.set(name, uri);
  while (thumbCache.size > THUMB_CACHE_MAX) {
    const oldest = thumbCache.keys().next().value;
    if (oldest === undefined) break;
    thumbCache.delete(oldest);
  }
}

function cachedThumb(name: string): string | undefined {
  const uri = thumbCache.get(name);
  if (uri !== undefined) {
    thumbCache.delete(name);
    thumbCache.set(name, uri);
  }
  return uri;
}

// Rows are addressed by data-idx, so a response that lands after another chunk
// rendered is still applied to the right row.
async function loadThumbs(entries: ThumbEntry[]): Promise<void> {
  const missing = entries.filter((e) => cachedThumb(e.name) === undefined);
  for (let i = 0; i < missing.length; i += THUMB_BATCH) {
    const batch = missing.slice(i, i + THUMB_BATCH);
    let result: Awaited<ReturnType<typeof window.api.folder.thumbs>>;
    try {
      result = await window.api.folder.thumbs(batch.map((e) => e.name));
    } catch (e) {
      rlog.warn("RENDERER", `Thumbnail batch failed: ${errorMessage(e) ?? e}`);
      return;
    }
    for (const [name, uri] of Object.entries(result.thumbs || {})) cacheThumb(name, uri);
    for (const e of batch) {
      const uri = cachedThumb(e.name);
      const thumb = rowFor(e.idx)?.querySelector<HTMLImageElement>(".img-thumb");
      if (uri && thumb) thumb.src = uri;
    }
  }
}

// Rows are innerHTML strings with one delegated click handler: far cheaper
// than createElement and a closure per row on folders of thousands of images.

function rowFor(idx: number): Element | null {
  return list.querySelector(`.img-item[data-idx="${idx}"]`);
}

// Native right-click menu; the host reports the image index back with the action.
function rowMenuStyle(idx: number): string {
  return `--custom-contextmenu: image-menu; --custom-contextmenu-data: ${idx}`;
}

function imageItemHtml(img: ImageEntry, i: number): string {
  const name = escapeHtml(img.name);
  const uri = cachedThumb(img.name);
  const thumb = uri !== undefined ? ` src="${uri}"` : "";
  return (
    `<div class="img-item${i === state.currentIdx ? " active" : ""}" data-idx="${i}" style="${rowMenuStyle(i)}">` +
    `<img class="img-thumb"${thumb} alt="">` +
    `<div class="img-info"><div class="img-name" title="${name}">${name}</div>` +
    `<div class="img-meta"><span class="status-dot ${STATUS_DOTS[imgStatus(img)]}"></span>` +
    `<span class="img-status">${statusText(img)}</span></div></div>` +
    `<button type="button" class="img-item-del row-action" title="Delete image" aria-label="Delete ${name}">${icon("trash")}</button></div>`
  );
}

// Bottom marker: when it scrolls into view there are more rows to append.
const sentinel = document.createElement("div");
sentinel.className = "img-list-sentinel";
new IntersectionObserver(
  (entries) => {
    if (entries.some((e) => e.isIntersecting)) appendImageChunk();
  },
  { root: list, rootMargin: "600px" },
).observe(sentinel);

// Append the next slice of state.visible. Re-adding the sentinel after the new
// rows keeps it last and re-arms the observer for the following chunk.
function appendImageChunk(count = LIST_CHUNK): void {
  const start = state.rendered;
  const end = Math.min(start + count, state.visible.length);
  sentinel.remove();
  if (end <= start) return;
  const added: ThumbEntry[] = state.visible
    .slice(start, end)
    .map((i) => ({ name: state.images[i].name, idx: i }));
  list.insertAdjacentHTML(
    "beforeend",
    added.map(({ idx }) => imageItemHtml(state.images[idx], idx)).join(""),
  );
  state.rendered = end;
  if (end < state.visible.length) list.appendChild(sentinel);
  loadThumbs(added);
}

// Make sure image idx has a row before highlighting or scrolling to it: arrow
// navigation and session restore can land far past what has been appended.
// ponytail: appends everything up to idx rather than windowing around it, so
// a restore onto image 9000 still builds 9000 rows (cheap with
// content-visibility: auto, but not free). Virtualize if that ever bites.
function ensureRowRendered(idx: number): void {
  const at = state.visible.indexOf(idx);
  if (at >= state.rendered) appendImageChunk(at - state.rendered + LIST_CHUNK);
}

function setImageCount(n: number): void {
  byId("image-count").textContent = String(n);
}

export function renderImageList(): void {
  const search = currentSearch();
  updateFilterCounts(search);
  state.rendered = 0;
  if (!state.images.length) {
    state.visible = [];
    list.innerHTML = '<div class="empty-state">No images</div>';
    setImageCount(0);
    return;
  }
  // Resolve the filter once into image indices; the count comes from this,
  // not the DOM, so it is right while most rows are still unbuilt.
  state.visible = [];
  state.images.forEach((img, i) => {
    if (matchesFilters(img, search)) state.visible.push(i);
  });
  list.innerHTML = state.visible.length
    ? ""
    : '<div class="empty-state">No images match this filter</div>';
  setImageCount(state.visible.length);
  appendImageChunk();
  if (state.currentIdx >= 0) ensureRowRendered(state.currentIdx);
  updateNavBar();
}

// Drop image idx from state.visible, keeping `rendered` consistent.
function dropFromVisible(idx: number): void {
  const at = state.visible.indexOf(idx);
  if (at < 0) return;
  state.visible.splice(at, 1);
  if (at < state.rendered) state.rendered--;
}

// Refresh one row after image idx's labels changed: patch it in place, or add
// or drop it when the change moved it in or out of the active filter.
export function updateImageStatus(idx: number): void {
  const img = state.images[idx];
  const search = currentSearch();
  const matches = matchesFilters(img, search);
  const listed = state.visible.includes(idx);
  if (matches && !listed) {
    renderImageList();
    return;
  }
  if (listed && !matches) {
    rowFor(idx)?.remove();
    dropFromVisible(idx);
    setImageCount(state.visible.length);
  } else if (matches) {
    const row = rowFor(idx);
    if (row) {
      row
        .querySelector(".status-dot")
        ?.setAttribute("class", `status-dot ${STATUS_DOTS[imgStatus(img)]}`);
      const statusEl = row.querySelector(".img-status");
      if (statusEl) statusEl.textContent = statusText(img);
    }
  }
  updateFilterCounts(search);
}

// Call after image idx was removed from state.images. Patches the rows in
// place: a full re-render of a 10k-image folder takes seconds, while the
// delete itself is ~5 ms. Every later image shifts down by one, both in
// state.visible and in the data-idx of rows already built.
export function removeImageRow(idx: number): void {
  if (!state.images.length) {
    renderImageList();
    return;
  }
  dropFromVisible(idx);
  state.visible = state.visible.map((i) => (i > idx ? i - 1 : i));
  for (const el of list.querySelectorAll<HTMLElement>(".img-item")) {
    const i = Number(el.dataset.idx);
    if (i === idx) el.remove();
    else if (i > idx) {
      el.dataset.idx = String(i - 1);
      el.setAttribute("style", rowMenuStyle(i - 1));
    }
  }
  setImageCount(state.visible.length);
  updateFilterCounts(currentSearch());
}

// Move the highlight without rebuilding the list, so navigation stays O(1)
// regardless of folder size.
export function setActiveImageItem(idx: number): void {
  ensureRowRendered(idx);
  list.querySelector(".img-item.active")?.classList.remove("active");
  const row = rowFor(idx);
  if (row) {
    row.classList.add("active");
    row.scrollIntoView({ block: "nearest" });
  }
}

list.addEventListener("click", (ev) => {
  if (state.reindexing) return;
  if (!(ev.target instanceof window.Element)) return;
  const idx = Number(ev.target.closest<HTMLElement>(".img-item")?.dataset.idx);
  if (!Number.isInteger(idx)) return;
  if (ev.target.closest(".img-item-del")) deleteImage(idx);
  else loadImage(idx);
});

searchInput.addEventListener("input", renderImageList);

byId("img-filter-tabs").addEventListener("click", (e) => {
  if (!(e.target instanceof window.Element)) return;
  const tab = e.target.closest<HTMLElement>(".img-filter-tab");
  if (!tab) return;
  const filter = STATUS_TABS.find((t) => t === tab.dataset.filter);
  if (!filter) return;
  setStatusFilter(filter);
  renderImageList();
});

function setStatusFilter(filter: ImageFilter): void {
  state.imgFilter = filter;
  document
    .querySelectorAll<HTMLElement>("#img-filter-tabs .img-filter-tab")
    .forEach((t) => t.classList.toggle("active", t.dataset.filter === filter));
}

// Class ids are indices into state.classes.
function buildClassFilterList(): void {
  const wrap = byId("img-classfilter-list");
  if (!state.classes.length) {
    wrap.innerHTML = '<div class="icf-empty">No classes in this project yet</div>';
    return;
  }
  wrap.innerHTML = state.classes
    .map(
      (c, i) => `
    <label class="icf-item">
      <input type="checkbox" data-class="${i}" ${state.classFilter.has(i) ? "checked" : ""}>
      <span class="icf-dot" style="background:${escapeHtml(c.color)};"></span>
      <span class="icf-name">${i} · ${escapeHtml(c.name)}</span>
    </label>`,
    )
    .join("");
}

function updateClassFilterBadge(): void {
  const badge = byId("img-classfilter-badge");
  const n = state.classFilter.size;
  badge.textContent = String(n);
  badge.classList.toggle("hidden", n === 0);
  classFilterBtn.classList.toggle("active", n > 0);
}

// Keep the class filter valid as classes are added or removed, and refresh the
// menu if it is open.
export function syncClassFilterToClasses(): void {
  if (state.classFilter.size) {
    for (const id of state.classFilter) {
      if (id >= state.classes.length) state.classFilter.delete(id);
    }
    updateClassFilterBadge();
  }
  if (!classFilterMenu.classList.contains("hidden")) buildClassFilterList();
}

export function resetImageFilters(): void {
  setStatusFilter("all");
  state.classFilter.clear();
  updateClassFilterBadge();
}

classFilterBtn.addEventListener("click", (e) => {
  e.stopPropagation();
  if (classFilterMenu.classList.contains("hidden")) buildClassFilterList();
  classFilterMenu.classList.toggle("hidden");
});
document.addEventListener("click", (e) => {
  if (!(e.target instanceof window.Node)) return;
  if (!classFilterMenu.contains(e.target) && !classFilterBtn.contains(e.target)) {
    classFilterMenu.classList.add("hidden");
  }
});
byId("img-classfilter-list").addEventListener("change", (e) => {
  if (!(e.target instanceof window.HTMLInputElement)) return;
  const id = Number(e.target.dataset.class);
  if (e.target.checked) state.classFilter.add(id);
  else state.classFilter.delete(id);
  updateClassFilterBadge();
  renderImageList();
});
byId("img-classfilter-clear").addEventListener("click", () => {
  state.classFilter.clear();
  buildClassFilterList();
  updateClassFilterBadge();
  renderImageList();
});

// The next image after `from` in direction dir that the current filters show,
// or -1 at the edge: navigation stays inside the section the user is looking
// at. With no filter it stops on the first step; with one it costs a cheap
// predicate per skipped image and builds no list.
export function nextFilteredIndex(from: number, dir: number): number {
  const n = state.images.length;
  if (!filtersActive()) {
    const next = from + dir;
    return next >= 0 && next < n ? next : -1;
  }
  const search = currentSearch();
  for (let i = from + dir; i >= 0 && i < n; i += dir) {
    if (matchesFilters(state.images[i], search)) return i;
  }
  return -1;
}

export function updateNavBar(): void {
  const n = state.images.length;
  const i = state.currentIdx;
  // Filtered, the indicator stays the folder position plus the section name.
  // The position within the section needs a walk of the whole list, ~15 ms
  // per keypress on a 10k-image folder; the section size is on its tab.
  let section = "";
  if (filtersActive())
    section = ` · ${(state.imgFilter !== "all" && STATUS_NAMES[state.imgFilter]) || "Filtered"}`;
  const goto = byId<HTMLInputElement>("nav-goto");
  goto.disabled = !n;
  goto.max = String(n);
  goto.value = n ? String(i + 1) : "";
  byId("nav-total").textContent = n ? `/ ${n}${section}` : "—";
  byId<HTMLButtonElement>("prev-btn").disabled = nextFilteredIndex(i, -1) < 0;
  byId<HTMLButtonElement>("next-btn").disabled = nextFilteredIndex(i, 1) < 0;
}

export function navigate(dir: number): void {
  if (state.reindexing) return;
  const next = nextFilteredIndex(state.currentIdx, dir);
  if (next >= 0) loadImage(next); // loadImage flushes the outgoing image's save
}

const gotoInput = byId<HTMLInputElement>("nav-goto");
gotoInput.addEventListener("keydown", (e) => {
  if (e.key === "Enter") {
    const n = Math.round(Number(gotoInput.value));
    if (gotoInput.value.trim() && Number.isFinite(n) && !state.reindexing) {
      const idx = Math.min(Math.max(n, 1), state.images.length) - 1;
      // Snap to the nearest image the filters show, forward first.
      let target = nextFilteredIndex(idx - 1, 1);
      if (target < 0) target = nextFilteredIndex(idx + 1, -1);
      if (target >= 0) loadImage(target);
    }
    updateNavBar();
    gotoInput.blur();
  } else if (e.key === "Escape") {
    updateNavBar();
    gotoInput.blur();
  }
});
gotoInput.addEventListener("blur", updateNavBar);
byId("prev-btn").addEventListener("click", () => navigate(-1));
byId("next-btn").addEventListener("click", () => navigate(1));
