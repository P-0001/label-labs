import { state } from "../core/state.js";
import { byId, icon, escapeHtml } from "../core/ui.js";
import { readStored, writeStored, removeStored } from "../core/storage.js";
import { openFolder } from "./open.js";

const SESSION_KEY = "as-last-session";
const RECENT_KEY = "as-recent-folders";
const RECENT_MAX = 10;

const recentMenu = byId("recent-folders-menu");
const recentToggle = byId("recent-folders-toggle");

// The open folder and current image, so the next launch resumes where the
// user left off.

export function saveSession() {
  if (!state.currentFolder || state.currentIdx < 0) return;
  const img = state.images[state.currentIdx];
  writeStored(SESSION_KEY, { folder: state.currentFolder, image: img ? img.name : null });
}

export function forgetSession() {
  removeStored(SESSION_KEY);
}

export async function restoreLastSession() {
  const session = readStored(SESSION_KEY, null);
  if (!session || typeof session !== "object") return;
  const folder: unknown = Reflect.get(session, "folder");
  const image: unknown = Reflect.get(session, "image");
  if (folder && typeof folder === "string")
    await openFolder(folder, { startImage: typeof image === "string" ? image : null, quiet: true });
}

function loadRecentFolders(): string[] {
  const folders = readStored(RECENT_KEY, []);
  return Array.isArray(folders) ? folders.map(String) : [];
}

function saveRecentFolders(folders: string[]) {
  writeStored(RECENT_KEY, folders.slice(0, RECENT_MAX));
}

export function pushRecentFolder(folderPath: string) {
  if (!folderPath) return;
  saveRecentFolders([folderPath, ...loadRecentFolders().filter((p) => p !== folderPath)]);
}

function renderRecentMenu() {
  const folders = loadRecentFolders();
  if (!folders.length) {
    recentMenu.innerHTML = '<div class="recent-folder-empty">No recent folders yet</div>';
    return;
  }
  recentMenu.innerHTML = folders
    .map((p) => {
      const path = escapeHtml(p);
      return `
    <div class="recent-folder" data-path="${path}">
      <span class="recent-folder-name" title="${path}">${path}</span>
      <button type="button" class="recent-folder-x row-action" title="Remove from recent folders" aria-label="Remove ${path} from recent folders">${icon("close")}</button>
    </div>`;
    })
    .join("");
}

recentMenu.addEventListener("click", (ev) => {
  const target = ev.target instanceof window.Element ? ev.target : null;
  const row = target?.closest<HTMLElement>(".recent-folder");
  if (!target || !row) return;
  const folderPath = row.dataset.path ?? "";
  if (target.closest(".recent-folder-x")) {
    saveRecentFolders(loadRecentFolders().filter((p) => p !== folderPath));
    renderRecentMenu();
    return;
  }
  recentMenu.classList.remove("open");
  openFolder(folderPath);
});

recentToggle.onclick = (e) => {
  e.stopPropagation();
  if (!recentMenu.classList.contains("open")) renderRecentMenu();
  recentMenu.classList.toggle("open");
};

document.addEventListener("click", (e) => {
  const target = e.target instanceof window.Node ? e.target : null;
  if (!recentMenu.contains(target) && !recentToggle.contains(target)) {
    recentMenu.classList.remove("open");
  }
});
