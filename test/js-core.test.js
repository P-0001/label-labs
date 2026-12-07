/* global Bun */
import { expect, test } from "bun:test";
import fs from "node:fs";
import path from "node:path";

import "./browser-mock.js";
import { updateRecentModels, thumbnailCacheSize } from "../src/app.js";
import { clearThumbnails, cacheThumb } from "../src/images/list.js";
import { state } from "../src/core/state.js";
import { renderLabelList } from "../src/labels/panel.js";
import { icon, formatNumber, plural, megabytes } from "../src/core/ui.js";
import { refreshStatsDisplay, renderResources } from "../src/settings/panel.js";
import { setTool, finishPose, cancelDrawing } from "../src/canvas/input.js";
import { canvas, wrap } from "../src/canvas/view.js";
import { undo } from "../src/labels/store.js";

test("tool shortcuts work after clicking a toolbar button", () => {
  const originalTool = state.tool;
  const button = document.querySelector('.tool-btn[data-tool="bbox"]');
  document.getElementById("tutorial-pop").classList.add("hidden");
  try {
    button.click();
    button.focus();
    button.dispatchEvent(
      new window.KeyboardEvent("keydown", { key: "m", code: "KeyM", bubbles: true }),
    );
    expect(state.tool).toBe("pan");
  } finally {
    button.blur();
    setTool(originalTool);
  }
});

test("Ctrl+E opens dataset export from a focused toolbar button", async () => {
  const originalExport = window.api.exportDataset;
  const exportButton = document.getElementById("export-btn");
  const wasDisabled = exportButton.disabled;
  exportButton.disabled = false;
  const modal = document.getElementById("export-modal");
  const button = document.querySelector('.tool-btn[data-tool="bbox"]');
  window.api.exportDataset = {
    preview: async () => ({ total: 0, labeled: 0, background: 0, train: 0, val: 0 }),
  };
  document.getElementById("tutorial-pop").classList.add("hidden");
  try {
    button.focus();
    const event = new window.KeyboardEvent("keydown", {
      key: "e",
      code: "KeyE",
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    });
    button.dispatchEvent(event);
    await Promise.resolve();
    expect(modal.classList.contains("open")).toBe(true);
    expect(event.defaultPrevented).toBe(true);
  } finally {
    modal.classList.remove("open");
    button.blur();
    window.api.exportDataset = originalExport;
    exportButton.disabled = wasDisabled;
  }
});

function withCanvasInput(work) {
  const original = { ...state };
  const width = Object.getOwnPropertyDescriptor(wrap, "clientWidth");
  const height = Object.getOwnPropertyDescriptor(wrap, "clientHeight");
  Object.defineProperties(wrap, {
    clientWidth: { configurable: true, value: 400 },
    clientHeight: { configurable: true, value: 300 },
  });
  Object.assign(state, {
    imgEl: {},
    imgWidth: 1000,
    imgHeight: 800,
    zoom: 1,
    pan: { x: 0, y: 0 },
    labels: [],
    history: [],
    classes: ["Object"],
    selectedClass: 0,
    selectedLabel: -1,
    reindexing: false,
    spaceDown: false,
    loadedIdx: -1,
    saveTimer: null,
  });
  setTool("bbox");
  const mouse = (type, x, y, options = {}) => {
    const rect = canvas.getBoundingClientRect();
    const target = type === "mouseup" ? window : canvas;
    target.dispatchEvent(
      new window.MouseEvent(type, {
        clientX: rect.left + x,
        clientY: rect.top + y,
        bubbles: true,
        cancelable: true,
        ...options,
      }),
    );
  };
  try {
    work(mouse);
  } finally {
    cancelDrawing();
    clearTimeout(state.saveTimer);
    Object.assign(state, original);
    if (width) Object.defineProperty(wrap, "clientWidth", width);
    else delete wrap.clientWidth;
    if (height) Object.defineProperty(wrap, "clientHeight", height);
    else delete wrap.clientHeight;
  }
}

test("Shift right-drag pans in bbox and pose without placing or changing tools", () => {
  withCanvasInput((mouse) => {
    for (const tool of ["bbox", "pose"]) {
      setTool(tool);
      state.pan = { x: 0, y: 0 };
      mouse("mousedown", 100, 100, { button: 2, shiftKey: true });
      mouse("mousemove", 140, 130, { buttons: 2, shiftKey: true });
      // Releasing a different button must not end the pan.
      mouse("mouseup", 140, 130, { button: 0 });
      mouse("mousemove", 145, 135, { buttons: 2 });
      mouse("mouseup", 145, 135, { button: 2 });
      mouse("contextmenu", 145, 135, { button: 2 });
      expect(state.pan).toEqual({ x: 45, y: 35 });
      expect(state.tool).toBe(tool);
      expect(state.labels).toEqual([]);
      expect(state.poseBox).toBeNull();
      expect(state.drawing).toBe(false);
      expect(wrap.classList.contains("tool-pan")).toBe(false);
    }
  });
});

test("panning an unfinished pose preserves its image geometry and does not finish it", () => {
  withCanvasInput((mouse) => {
    setTool("pose");
    mouse("mousedown", 100, 100);
    mouse("mouseup", 200, 200);
    mouse("mousedown", 140, 150);
    mouse("mouseup", 140, 150);
    mouse("mousedown", 100, 100, { button: 2, shiftKey: true });
    mouse("mousemove", 140, 130, { buttons: 2, shiftKey: true });
    mouse("mouseup", 140, 130, { button: 2 });
    mouse("contextmenu", 140, 130, { button: 2 });
    expect(state.labels).toHaveLength(0);
    expect(state.poseBox).not.toBeNull();
    finishPose();
    expect(state.labels[0]).toMatchObject({
      type: "pose",
      x1: 100,
      y1: 100,
      x2: 200,
      y2: 200,
      keypoints: [{ x: 140, y: 150, v: 2 }],
    });
  });
});

test("Ctrl left-drag uses one tenth speed for bbox and pose box placement", () => {
  withCanvasInput((mouse) => {
    for (const tool of ["bbox", "pose"]) {
      state.labels = [];
      setTool(tool);
      mouse("mousedown", 100, 100, { ctrlKey: true });
      mouse("mousemove", 300, 200, { ctrlKey: true, buttons: 1 });
      expect(state.mousePos).toEqual({ x: 120, y: 110 });
      expect(canvas.style.cursor).toBe("none");
      mouse("mouseup", 300, 200, { ctrlKey: true });
      if (tool === "pose") finishPose();
      expect(state.labels[0]).toMatchObject({ type: tool, x1: 100, y1: 100, x2: 120, y2: 110 });
      expect(state.precisionPointer).toBeNull();
      expect(canvas.style.cursor).toBe("");
    }
  });
});

test("precision movement stays continuous when Ctrl changes during a drag", () => {
  withCanvasInput((mouse) => {
    mouse("mousedown", 100, 100);
    mouse("mousemove", 120, 120, { buttons: 1 });
    mouse("mousemove", 220, 220, { buttons: 1, ctrlKey: true });
    expect(state.mousePos).toEqual({ x: 130, y: 130 });
    mouse("mousemove", 230, 230, { buttons: 1 });
    expect(state.mousePos).toEqual({ x: 140, y: 140 });
    mouse("mouseup", 230, 230);
    expect(state.labels[0]).toMatchObject({ x1: 100, y1: 100, x2: 140, y2: 140 });
  });
});

test("precision pose keypoint placement follows the slowed pointer", () => {
  withCanvasInput((mouse) => {
    setTool("pose");
    mouse("mousedown", 100, 100);
    mouse("mouseup", 250, 250);
    mouse("mousedown", 140, 140, { ctrlKey: true });
    mouse("mousemove", 200, 180, { ctrlKey: true, buttons: 1 });
    mouse("mouseup", 200, 180, { ctrlKey: true });
    finishPose();
    expect(state.labels[0].keypoints).toEqual([{ x: 146, y: 144, v: 2 }]);
  });
});

test("subpixel precision moves and resizes can be undone for bbox and pose labels", () => {
  withCanvasInput((mouse) => {
    for (const type of ["bbox", "pose"]) {
      for (const [x, y, field] of [
        [150, 150, "x1"],
        [200, 150, "x2"],
      ]) {
        const original = {
          type,
          class_id: 0,
          x1: 100,
          y1: 100,
          x2: 200,
          y2: 200,
          ...(type === "pose" ? { keypoints: [{ x: 140, y: 140, v: 2 }] } : {}),
        };
        state.labels = [structuredClone(original)];
        state.history = [];
        state.selectedLabel = 0;
        mouse("mousedown", x, y, { ctrlKey: true });
        mouse("mousemove", x + 1, y, { ctrlKey: true, buttons: 1 });
        mouse("mouseup", x + 1, y, { ctrlKey: true });
        expect(state.labels[0][field]).toBeCloseTo(original[field] + 0.1);
        expect(state.history).toHaveLength(1);
        undo();
        expect(state.labels).toEqual([original]);
      }
    }
  });
});

test("right clicks do not start drawing and blur aborts temporary gestures", () => {
  withCanvasInput((mouse) => {
    mouse("mousedown", 100, 100, { button: 2 });
    mouse("mouseup", 200, 200, { button: 2 });
    expect(state.labels).toHaveLength(0);
    mouse("mousedown", 100, 100, { ctrlKey: true });
    mouse("mousemove", 200, 200, { ctrlKey: true, buttons: 1 });
    state.spaceDown = true;
    window.dispatchEvent(new window.Event("blur"));
    expect(state.drawing).toBe(false);
    expect(state.precisionPointer).toBeNull();
    expect(state.spaceDown).toBe(false);
    expect(canvas.style.cursor).toBe("");
    mouse("mouseup", 200, 200);
    expect(state.labels).toHaveLength(0);
  });
});

test("pending pose geometry stays attached to the image through zoom and pan", () => {
  withCanvasInput((mouse) => {
    setTool("pose");
    mouse("mousedown", 100, 100);
    mouse("mouseup", 200, 200);
    mouse("mousedown", 140, 150);
    mouse("mouseup", 140, 150);
    expect(state.posePoints).toEqual([{ x: 140, y: 150 }]);
    state.zoom = 2;
    state.pan = { x: 10, y: 20 };
    finishPose();
    expect(state.labels[0]).toMatchObject({
      x1: 100,
      y1: 100,
      x2: 200,
      y2: 200,
      keypoints: [{ x: 140, y: 150, v: 2 }],
    });
  });
});

test("blur keeps a pose in progress but aborts the pointer gesture", () => {
  withCanvasInput((mouse) => {
    setTool("pose");
    mouse("mousedown", 100, 100);
    mouse("mouseup", 200, 200);
    mouse("mousedown", 140, 150);
    window.dispatchEvent(new window.Event("blur"));
    expect(state.poseBox.end).not.toBeNull();
    expect(state.posePoints).toHaveLength(1);
    mouse("mouseup", 140, 150);
    mouse("mousedown", 110, 120);
    mouse("mouseup", 110, 120);
    finishPose();
    expect(state.labels[0].keypoints).toHaveLength(2);
    // A box still being dragged is dropped.
    mouse("mousedown", 300, 300);
    window.dispatchEvent(new window.Event("blur"));
    expect(state.poseBox).toBeNull();
    expect(state.drawing).toBe(false);
  });
});

test("a missed mouseup does not leave a stale gesture that blocks or commits", () => {
  withCanvasInput((mouse) => {
    mouse("mousedown", 100, 100);
    // The button was released outside the window: the next press starts fresh.
    mouse("mousedown", 300, 300);
    mouse("mouseup", 350, 350);
    expect(state.labels).toHaveLength(1);
    expect(state.labels[0]).toMatchObject({ x1: 300, y1: 300, x2: 350, y2: 350 });
    // Moving with no button held also drops the gesture.
    mouse("mousedown", 10, 10);
    mouse("mousemove", 100, 100, { buttons: 0 });
    mouse("mouseup", 100, 100);
    expect(state.labels).toHaveLength(1);
    // A second button pressed mid-drag leaves the drag alone.
    mouse("mousedown", 10, 10);
    mouse("mousedown", 50, 50, { button: 2, buttons: 3 });
    mouse("mouseup", 60, 60);
    expect(state.labels).toHaveLength(2);
  });
});

test("contextmenu from a Ctrl+left-click does not finish the pose, a right-click does", () => {
  withCanvasInput((mouse) => {
    setTool("pose");
    mouse("mousedown", 100, 100);
    mouse("mouseup", 200, 200);
    mouse("mousedown", 140, 150, { ctrlKey: true });
    mouse("contextmenu", 140, 150, { ctrlKey: true });
    mouse("mouseup", 140, 150, { ctrlKey: true });
    expect(state.labels).toHaveLength(0);
    expect(state.posePoints).toHaveLength(1);
    mouse("mousedown", 150, 150, { button: 2 });
    mouse("contextmenu", 150, 150, { button: 2 });
    expect(state.labels).toHaveLength(1);
  });
});

test("display numbers use locale grouping and preserve units", () => {
  expect(formatNumber(1234567)).toBe((1234567).toLocaleString());
  expect(formatNumber(0)).toBe("0");
  expect(plural(1, "image")).toBe("1 image");
  expect(plural(12345, "image")).toBe(`${(12345).toLocaleString()} images`);
  expect(plural(12345, "box", "boxes")).toBe(`${(12345).toLocaleString()} boxes`);
  expect(megabytes(1234.5 * 1048576)).toBe(
    (1234.5).toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 }),
  );
});

test("batch auto-label progress estimates remaining time and clears it while saving", async () => {
  const originalAI = window.api.ai;
  const originalLabels = window.api.labels;
  const originalState = {
    images: state.images,
    currentIdx: state.currentIdx,
    aiRunning: state.aiRunning,
  };
  const originalMode = document.querySelector('input[name="ai-mode"]:checked');
  const runButton = document.getElementById("ai-run-btn");
  const wasDisabled = runButton.disabled;
  const progress = document.getElementById("ai-progress-text");
  let onPredict;
  let onSave;
  let predictReleased = false;
  let saveReleased = false;
  window.api.ai = {
    ...originalAI,
    onBatchProgress: (handler) => {
      onPredict = handler;
      return () => {
        predictReleased = true;
      };
    },
    predictBatch: async () => {
      for (const [done, total, ipps, expected] of [
        [0, 100, 0, "ETA estimating…"],
        [25, 100, 2.5, "ETA 30s"],
        [10, 1000, 2, "ETA 8m 15s"],
        [1, 7201, 1, "ETA 2h 0m"],
        [99, 100, 1000, "ETA 1s"],
        [10, 100, NaN, "ETA estimating…"],
        [10, 100, Infinity, "ETA estimating…"],
      ]) {
        onPredict({ done, total, ipps, current: done ? "image.jpg" : null });
        expect(progress.textContent).toContain(expected);
        expect(progress.textContent).not.toMatch(/NaN|Infinity/);
      }
      onPredict({ done: 100, total: 100, ipps: 2, current: null });
      expect(progress.textContent).not.toContain("ETA");
      return { items: [], total: 100 };
    },
  };
  window.api.labels = {
    ...originalLabels,
    onSaveBatchProgress: (handler) => {
      onSave = handler;
      return () => {
        saveReleased = true;
      };
    },
    saveBatch: async () => {
      expect(progress.textContent).not.toContain("ETA");
      onSave({ done: 0, total: 1, current: "image.jpg" });
      expect(progress.textContent).not.toContain("ETA");
      onSave({ done: 1, total: 1, current: null });
      return { total_labels: 0 };
    },
  };
  Object.assign(state, { images: [], currentIdx: -1, aiRunning: false });
  document.querySelector('input[name="ai-mode"][value="all"]').checked = true;
  try {
    await runButton.onclick();
    expect(document.getElementById("ai-result-box").className).toBe("success");
    expect(progress.textContent).toBe("Done");
    expect(predictReleased).toBe(true);
    expect(saveReleased).toBe(true);
  } finally {
    window.api.ai = originalAI;
    window.api.labels = originalLabels;
    Object.assign(state, originalState);
    originalMode.checked = true;
    runButton.disabled = wasDisabled;
  }
});

test("activity stats format large counts and default missing counters to zero", async () => {
  const originalGet = window.api.stats.get;
  try {
    window.api.stats.get = async () => ({
      viewed: 1234567,
      labeled: 12345,
      labels_made: 2345678,
      exported: 9876,
    });
    await refreshStatsDisplay();
    for (const [id, value] of Object.entries({
      "stat-viewed": 1234567,
      "stat-labeled": 12345,
      "stat-labels": 2345678,
      "stat-exported": 9876,
      "stat-auto": 0,
    })) {
      expect(document.getElementById(id).textContent).toBe(value.toLocaleString());
    }
  } finally {
    window.api.stats.get = originalGet;
    await refreshStatsDisplay();
  }
});

test("focused controls keep native keys while canvas shortcuts still work", () => {
  document.getElementById("tutorial-pop").classList.add("hidden");
  for (const target of [
    document.getElementById("settings-btn"),
    document.createElement("select"),
  ]) {
    if (!target.isConnected) document.body.append(target);
    const event = new window.KeyboardEvent("keydown", {
      key: " ",
      code: "Space",
      bubbles: true,
      cancelable: true,
    });
    target.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(false);
    expect(state.spaceDown).toBe(false);
    if (target.tagName === "SELECT") target.remove();
  }
  const event = new window.KeyboardEvent("keydown", {
    key: " ",
    code: "Space",
    bubbles: true,
    cancelable: true,
  });
  try {
    document.body.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(true);
    expect(state.spaceDown).toBe(true);
  } finally {
    document.body.dispatchEvent(
      new window.KeyboardEvent("keyup", { code: "Space", bubbles: true }),
    );
  }
});

test("label selection preserves keyboard focus and updates pressed state", () => {
  const previousLabels = state.labels;
  const previousSelection = state.selectedLabel;
  try {
    state.labels = [0, 1].map((class_id) => ({
      type: "bbox",
      class_id,
      x1: 0,
      y1: 0,
      x2: 10,
      y2: 10,
    }));
    state.selectedLabel = 0;
    renderLabelList();
    const buttons = [...document.querySelectorAll(".label-select")];
    buttons[1].focus();
    buttons[1].click();
    expect(state.selectedLabel).toBe(1);
    expect(document.activeElement).toBe(buttons[1]);
    expect(buttons.map((button) => button.getAttribute("aria-pressed"))).toEqual(["false", "true"]);
    expect(document.querySelectorAll(".label-item.selected").length).toBe(1);
    expect(document.getElementById("empty-canvas")).toBeNull();
  } finally {
    state.labels = previousLabels;
    state.selectedLabel = previousSelection;
    renderLabelList();
  }
});

test("thumbnail cache evicts old rows at the cap", () => {
  clearThumbnails();
  for (let i = 0; i < 1600; i++) {
    cacheThumb(`img${i}.jpg`, `data:image/jpeg;base64,${i}`);
  }
  expect(thumbnailCacheSize()).toBe(1500);
  clearThumbnails();
});

test("recent models promote newer uses and stay bounded", () => {
  const old = { path: "C:\\models\\best.onnx", name: "best.onnx", ts: 1 };
  const other = { path: "C:\\models\\other.onnx", name: "other.onnx", ts: 2 };
  const newer = { ...old, path: "c:\\MODELS\\best.onnx", ts: 3 };

  expect(updateRecentModels([other, old], newer, 2)).toStrictEqual([newer, other]);
});

test("modal close buttons close their target without closing other modals", async () => {
  await new Promise((resolve) => setImmediate(resolve));
  const modals = [...document.querySelectorAll(".modal-backdrop")];
  const buttons = [...document.querySelectorAll("[data-close]")];
  expect(buttons.length > 0).toBeTruthy();
  try {
    for (const button of buttons) {
      modals.forEach((modal) => modal.classList.add("open"));
      button.click();
      for (const modal of modals) {
        expect(modal.classList.contains("open")).toBe(modal.id !== button.dataset.close);
      }
    }
  } finally {
    modals.forEach((modal) => modal.classList.remove("open"));
  }
});

test("settings opens the data folder and reports failures", async () => {
  const original = window.api.app.openDataFolder;
  const button = document.getElementById("settings-open-data-btn");
  const toast = document.getElementById("toast");
  let calls = 0;
  try {
    expect(typeof button.onclick).toBe("function");
    window.api.app.openDataFolder = async () => {
      calls++;
      return { ok: true };
    };
    await button.onclick();
    expect(calls).toBe(1);
    window.api.app.openDataFolder = async () => ({ ok: false });
    await button.onclick();
    expect(toast.textContent).toBe("Could not open data folder");
    window.api.app.openDataFolder = async () => {
      throw new Error("Access denied");
    };
    await button.onclick();
    expect(toast.textContent).toBe("Access denied");
  } finally {
    if (original === undefined) delete window.api.app.openDataFolder;
    else window.api.app.openDataFolder = original;
    clearTimeout(toast._t);
    toast.className = "";
  }
});

test("settings update check shows each state and never renders notes as markup", async () => {
  const originalCheck = window.api.app.checkForUpdate;
  const originalOpen = window.api.app.openReleaseUrl;
  const button = document.getElementById("settings-update-btn");
  const area = document.getElementById("settings-update-result");
  const opened = [];
  window.api.app.openReleaseUrl = async (url) => {
    opened.push(url);
    return { ok: true };
  };
  const base = {
    currentVersion: "1.1.0",
    latestVersion: "1.1.0",
    updateAvailable: false,
    releaseName: "",
    notes: "",
    releaseUrl: "https://github.com/o/r/releases/tag/v1.2.0",
    assetName: "",
    downloadUrl: "",
    publishedAt: "",
  };
  try {
    let release;
    window.api.app.checkForUpdate = () => new Promise((resolve) => (release = resolve));
    const pending = button.onclick();
    expect(button.disabled).toBe(true);
    expect(area.hidden).toBe(false);
    expect(area.textContent).toContain("Checking");
    release(base);
    await pending;
    expect(button.disabled).toBe(false);
    expect(area.textContent).toBe("Label Labs 1.1.0 is up to date.");

    window.api.app.checkForUpdate = async () => ({
      ...base,
      latestVersion: "1.2.0",
      updateAvailable: true,
      notes: "<img src=x onerror=alert(1)>\nfixes",
      assetName: "Label-Labs-1.2.0-linux-x64.tar.gz",
      downloadUrl: "https://github.com/o/r/releases/download/v1.2.0/a.tar.gz",
    });
    await button.onclick();
    expect(area.textContent).toContain("Version 1.2.0 is available");
    expect(area.querySelector("img")).toBeNull();
    expect(area.querySelector("pre").textContent).toContain("<img src=x");
    expect(area.textContent).toContain("Label-Labs-1.2.0-linux-x64.tar.gz");
    const [download, view] = area.querySelectorAll("button");
    expect(download.textContent).toBe("Download");
    await download.onclick();
    await view.onclick();
    expect(opened).toEqual([
      "https://github.com/o/r/releases/download/v1.2.0/a.tar.gz",
      "https://github.com/o/r/releases/tag/v1.2.0",
    ]);

    window.api.app.checkForUpdate = async () => {
      throw new Error("offline");
    };
    await button.onclick();
    expect(area.classList.contains("error")).toBe(true);
    expect(area.textContent).toContain("Could not check for updates");
    expect(button.textContent).toBe("Retry");
    expect(button.disabled).toBe(false);
  } finally {
    window.api.app.checkForUpdate = originalCheck;
    window.api.app.openReleaseUrl = originalOpen;
    if (originalCheck === undefined) delete window.api.app.checkForUpdate;
    if (originalOpen === undefined) delete window.api.app.openReleaseUrl;
  }
});

test("settings resources populate from the snapshot and apply with validation", async () => {
  const original = window.api.settings;
  const snapshot = {
    resources: { cpuWorkers: 2, memoryLimitMB: 0, gpuDevice: 1 },
    logicalCpus: 4,
    defaultWorkers: 3,
  };
  const sent = [];
  window.api.settings = {
    get: async () => snapshot,
    setResources: async (r) => {
      sent.push(r);
      if (r.gpuDevice === 9) throw new Error("backend says no");
      return { ...snapshot, resources: r };
    },
  };
  const workers = document.getElementById("settings-cpu-workers");
  const memory = document.getElementById("settings-memory-limit");
  const gpu = document.getElementById("settings-gpu-device");
  const status = document.getElementById("settings-resources-status");
  const apply = document.getElementById("settings-resources-apply");
  try {
    await renderResources();
    expect(workers.type).toBe("range");
    expect(workers.max).toBe("4");
    expect([workers.value, memory.value, gpu.value]).toEqual(["2", "0", "1"]);
    memory.value = "100";
    await apply.onclick();
    expect(sent).toEqual([]);
    expect(status.textContent).toContain("Memory limit");
    expect(memory.getAttribute("aria-invalid")).toBe("true");
    memory.value = "2048";
    memory.dispatchEvent(new window.Event("input"));
    expect(memory.hasAttribute("aria-invalid")).toBe(false);
    gpu.value = "9";
    await apply.onclick();
    expect(sent).toEqual([{ cpuWorkers: 2, memoryLimitMB: 2048, gpuDevice: 9 }]);
    expect(status.textContent).toBe("backend says no");
    gpu.value = "0";
    await apply.onclick();
    expect(status.textContent).toBe("Saved");
  } finally {
    if (original === undefined) delete window.api.settings;
    else window.api.settings = original;
  }
});

test("resource sliders update readable values and preserve exact memory limits", async () => {
  const original = window.api.settings;
  const snapshot = {
    resources: { cpuWorkers: 0, memoryLimitMB: 12345, gpuDevice: 15 },
    logicalCpus: 16,
    defaultWorkers: 8,
  };
  const sent = [];
  window.api.settings = {
    get: async () => snapshot,
    setResources: async (resources) => {
      sent.push(resources);
      return { ...snapshot, resources };
    },
  };
  const memory = document.getElementById("settings-memory-limit");
  const slider = document.getElementById("settings-memory-slider");
  const apply = document.getElementById("settings-resources-apply");
  const controls = document.getElementById("settings-resources-controls");
  try {
    await renderResources();
    expect(document.getElementById("settings-cpu-value").textContent).toBe("Auto · 8 workers");
    expect(document.getElementById("settings-gpu-value").textContent).toBe("Device 15");
    expect(slider.getAttribute("aria-valuetext")).toBe("12345 MB");
    await apply.onclick();
    expect(sent[0]).toEqual(snapshot.resources);
    for (const [position, expected] of [
      [0, 0],
      [1, 512],
      [1000, 1048576],
    ]) {
      slider.value = String(position);
      slider.dispatchEvent(new window.Event("input"));
      expect(memory.value).toBe(String(expected));
      await apply.onclick();
      expect(sent.at(-1).memoryLimitMB).toBe(expected);
    }
    memory.value = "4096";
    memory.dispatchEvent(new window.Event("input"));
    expect(slider.getAttribute("aria-valuetext")).toBe("4096 MB");
    let finish;
    window.api.settings.setResources = () =>
      new Promise((resolve) => {
        finish = resolve;
      });
    const saving = apply.onclick();
    expect(controls.disabled).toBe(true);
    expect(apply.textContent).toBe("Saving…");
    finish(snapshot);
    await saving;
    expect(controls.disabled).toBe(false);
    expect(apply.textContent).toBe("Apply");
    window.api.settings.get = async () => {
      throw new Error("Settings unavailable");
    };
    await renderResources();
    expect(controls.disabled).toBe(true);
    expect(apply.disabled).toBe(true);
    expect(document.getElementById("settings-resources-status").textContent).toBe(
      "Settings unavailable",
    );
  } finally {
    window.api.settings = original;
  }
});

test("auto label opens its modal with the Wails AI status shape", async () => {
  const original = window.api.ai;
  const autoLabel = document.getElementById("auto-label-modal");
  const settings = document.getElementById("settings-modal");
  // Exactly what the typed AIStatus binding returns: there is no `installed`.
  window.api.ai = {
    status: async () => ({
      loaded: false,
      model_path: "",
      device: "cpu",
      device_name: "CPU",
      installing: false,
      active_tier: "cpu",
      converter_installed: false,
      backend: "go",
    }),
  };
  try {
    await document.getElementById("auto-label-btn").onclick();
    expect(autoLabel.classList.contains("open")).toBe(true);
    expect(settings.classList.contains("open")).toBe(false);
  } finally {
    autoLabel.classList.remove("open");
    settings.classList.remove("open");
    if (original === undefined) delete window.api.ai;
    else window.api.ai = original;
  }
});

test("destructive label actions refuse to start during auto-labeling", async () => {
  const clear = document.getElementById("clear-labels-btn");
  const original = window.api.labels?.clearAll;
  let calls = 0;
  window.api.labels = {
    clearAll: async () => {
      calls++;
    },
  };
  state.currentFolder = "folder";
  state.aiRunning = true;
  try {
    await clear.onclick();
    expect(calls).toBe(0);
    expect(document.getElementById("confirm-modal").classList.contains("open")).toBe(false);
  } finally {
    state.aiRunning = false;
    state.currentFolder = null;
    if (original) window.api.labels.clearAll = original;
  }
});

test("clear labels rechecks auto-labeling after confirmation", async () => {
  const clear = document.getElementById("clear-labels-btn");
  const original = window.api.labels?.clearAll;
  let calls = 0;
  window.api.labels = {
    clearAll: async () => {
      calls++;
      return { deleted: 0 };
    },
  };
  state.currentFolder = "folder";
  state.aiRunning = false;
  try {
    const pending = clear.onclick();
    await new Promise((resolve) => setImmediate(resolve));
    document.getElementById("confirm-ack").click();
    document.getElementById("confirm-ok").click();
    state.aiRunning = true;
    await pending;
    expect(calls).toBe(0);
  } finally {
    state.aiRunning = false;
    state.currentFolder = null;
    document.getElementById("confirm-modal").classList.remove("open");
    if (original) window.api.labels.clearAll = original;
  }
});

test("delete image refuses to start during auto-labeling", async () => {
  const original = window.api.folder?.deleteImage;
  let calls = 0;
  window.api.folder = {
    deleteImage: async () => {
      calls++;
    },
  };
  state.images = [{ name: "image.jpg" }];
  state.aiRunning = true;
  const row = document.createElement("div");
  row.className = "img-item";
  row.dataset.idx = "0";
  const button = document.createElement("button");
  button.className = "img-item-del";
  row.append(button);
  document.getElementById("image-list").append(row);
  try {
    button.click();
    await new Promise((resolve) => setImmediate(resolve));
    expect(calls).toBe(0);
    expect(document.getElementById("confirm-modal").classList.contains("open")).toBe(false);
  } finally {
    state.aiRunning = false;
    state.images = [];
    row.remove();
    if (original) window.api.folder.deleteImage = original;
  }
});

test("delete image rechecks auto-labeling after confirmation", async () => {
  const original = window.api.folder?.deleteImage;
  let calls = 0;
  window.api.folder = {
    deleteImage: async () => {
      calls++;
    },
  };
  state.images = [{ name: "image.jpg" }];
  state.aiRunning = false;
  const row = document.createElement("div");
  row.className = "img-item";
  row.dataset.idx = "0";
  const button = document.createElement("button");
  button.className = "img-item-del";
  button.innerHTML = icon("trash");
  row.append(button);
  document.getElementById("image-list").append(row);
  try {
    button.querySelector("use").dispatchEvent(new window.MouseEvent("click", { bubbles: true }));
    await new Promise((resolve) => setImmediate(resolve));
    document.getElementById("confirm-ok").click();
    state.aiRunning = true;
    await new Promise((resolve) => setImmediate(resolve));
    expect(calls).toBe(0);
  } finally {
    state.aiRunning = false;
    state.images = [];
    row.remove();
    document.getElementById("confirm-modal").classList.remove("open");
    if (original) window.api.folder.deleteImage = original;
  }
});

test("folder switching rechecks auto-labeling after pending save", async () => {
  const originalLabels = window.api.labels;
  const originalFolder = window.api.folder;
  let releaseSave;
  let opened = 0;
  window.api.labels = {
    save: async () =>
      new Promise((resolve) => {
        releaseSave = resolve;
      }),
  };
  window.api.folder = {
    pick: async () => "new-folder",
    open: async () => {
      opened++;
      return { folder: "new", images: [], count: 0 };
    },
    onProgress: () => () => {},
  };
  state.images = [{ name: "old.jpg" }];
  state.loadedIdx = 0;
  state.labels = [{ class_id: 0, x1: 0, y1: 0, x2: 1, y2: 1 }];
  state.savedSnapshot = "[]";
  state.aiRunning = false;
  try {
    await document.getElementById("open-folder-btn").onclick();
    await new Promise((resolve) => setImmediate(resolve));
    state.aiRunning = true;
    releaseSave();
    await new Promise((resolve) => setImmediate(resolve));
    expect(opened).toBe(0);
  } finally {
    state.aiRunning = false;
    state.images = [];
    state.loadedIdx = -1;
    window.api.labels = originalLabels;
    window.api.folder = originalFolder;
  }
});

test("all source modules parse without importing them", () => {
  const root = path.resolve("src");
  const files = [];
  function collect(directory) {
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
      const fullPath = path.join(directory, entry.name);
      if (entry.isDirectory()) collect(fullPath);
      else if (entry.isFile() && /\.[jt]s$/.test(entry.name)) files.push(fullPath);
    }
  }
  collect(root);

  expect(files.length > 0).toBeTruthy();
  const transpiler = new Bun.Transpiler({ loader: "ts" });
  for (const file of files) {
    expect(() => transpiler.transformSync(fs.readFileSync(file, "utf8"))).not.toThrow();
  }
});
