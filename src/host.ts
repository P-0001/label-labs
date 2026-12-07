// Native host integration: the app menu, right-click menus, close
// confirmation and sleep/wake events the Wails host sends to the renderer.
// Every action reuses existing UI behaviour; the host only names which one.
import { state } from "./core/state.js";
import { byId, toast, confirmDialog } from "./core/ui.js";
import { fitImage } from "./canvas/view.js";
import { redraw } from "./canvas/draw.js";
import { finishPose } from "./canvas/input.js";
import { labelToYoloLine } from "./canvas/geometry.js";
import { deleteLabel, loadImage, saveLabels } from "./labels/store.js";
import { deleteImage } from "./folder/actions.js";
import { refreshFolderState } from "./folder/open.js";
import { openSettings } from "./settings/panel.js";
import { errorMessage } from "./core/log.js";

const app = window.api.app;

// Unlike keyboard shortcuts these also work while an input has focus, but not
// behind the tutorial, a renumber or an open modal (Settings, Export, a confirm).
function hostActionsActive() {
  return (
    byId("tutorial-pop").classList.contains("hidden") &&
    !state.reindexing &&
    !document.querySelector(".modal-backdrop.open")
  );
}

// Clicking the real control keeps its enabled/disabled and busy checks.
const clickButton = (id: string) => () => {
  const button = byId<HTMLButtonElement>(id);
  if (!button.disabled) button.click();
};

const MENU_ACTIONS: Record<string, () => unknown> = {
  "open-folder": clickButton("open-folder-btn"),
  "refresh-folder": async () => {
    if (!state.images.length || state.aiRunning) return;
    try {
      await refreshFolderState();
    } catch (e) {
      toast(errorMessage(e) || "Could not refresh folder", "error");
    }
  },
  export: clickButton("export-btn"),
  "auto-label": clickButton("auto-label-btn"),
  "clear-labels": clickButton("clear-labels-btn"),
  settings: clickButton("settings-btn"),
  shortcuts: clickButton("st-shortcuts"),
  tutorial: clickButton("settings-tutorial-btn"),
  "open-data-folder": clickButton("settings-open-data-btn"),
  // Settings shows the version and platform; there is no separate About.
  about: openSettings,
};

async function copyYolo(index: number) {
  const label = state.labels[index];
  if (!label || !(state.imgWidth > 0 && state.imgHeight > 0)) return;
  try {
    await app.copyText(labelToYoloLine(label, state.imgWidth, state.imgHeight));
    toast("Copied YOLO line", "success");
  } catch {
    toast("Could not copy to clipboard", "error");
  }
}

const CONTEXT_ACTIONS: Record<string, Record<string, (index: number) => unknown>> = {
  label: {
    "copy-yolo": copyYolo,
    delete: (i) => deleteLabel(i),
  },
  image: {
    open: (i) => {
      if (state.images[i] && !state.reindexing) loadImage(i);
    },
    delete: (i) => deleteImage(i),
  },
  canvas: {
    "delete-selected": () => deleteLabel(),
    "finish-pose": () => {
      if (state.tool === "pose" && state.poseBox?.end) finishPose();
    },
    fit: () => {
      fitImage();
      redraw();
    },
  },
};

app.onMenuAction?.((id) => {
  if (hostActionsActive()) MENU_ACTIONS[id]?.();
});

app.onContextMenuAction?.((event) => {
  if (!hostActionsActive()) return;
  // The index arrives as the CSS custom property's text.
  const index = Number(String(event?.data ?? "").trim());
  CONTEXT_ACTIONS[event?.menu]?.[event?.action]?.(Number.isInteger(index) ? index : -1);
});

// The host cancelled a close because long work is running.
let closePrompt = false;
app.onCloseRequested?.(async () => {
  if (closePrompt) return;
  closePrompt = true;
  try {
    const answer = await confirmDialog({
      title: "Work in progress",
      message: "Auto-labeling, an export or a download is still running. Quit anyway?",
      ok: "Quit",
      danger: true,
    });
    if (answer.ok) await app.quitConfirmed();
  } catch {
    // The window simply stays open.
  } finally {
    closePrompt = false;
  }
});

// Sleep can end the process unclean: write pending edits first (a no-op when
// the loaded image has none). On wake, pick up changes made on disk meanwhile.
app.onSuspend?.(() => {
  saveLabels();
});
app.onResume?.(async () => {
  if (!state.images.length || state.aiRunning || !hostActionsActive()) return;
  try {
    await saveLabels();
    await refreshFolderState();
  } catch {
    // Quiet by design; the next manual refresh will report problems.
  }
});
