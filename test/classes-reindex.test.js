import { afterEach, expect, test } from "bun:test";

import "./browser-mock.js";
import { state } from "../src/core/state.js";
import { deleteClass, saveClasses } from "../src/classes/panel.js";
import { saveLabels } from "../src/labels/store.js";

const pendingImages = [];
globalThis.Image = class Image {
  constructor() {
    this.naturalWidth = 640;
    this.naturalHeight = 480;
    pendingImages.push(this);
  }
  set src(_value) {}
};
async function finishImageLoad() {
  const image = pendingImages.shift();
  if (image?.onload) await image.onload();
}
async function waitForImageRequest() {
  for (let i = 0; i < 10 && !pendingImages.length; i++)
    await new Promise((resolve) => setImmediate(resolve));
}

const originalApi = window.api;

function resetState() {
  pendingImages.length = 0;
  state.images = [];
  state.labels = [];
  state.classes = [];
  state.currentFolder = null;
  state.currentIdx = -1;
  state.loadedIdx = -1;
  state.savedSnapshot = null;
  state.savePromise = null;
  state.saveTimer = null;
  state.reindexing = false;
  state.aiRunning = false;
  state.visible = [];
  state.imgWidth = 640;
  state.imgHeight = 480;
}

function confirmDelete() {
  const promise = deleteClass(0, "person");
  document.getElementById("confirm-ok").click();
  return promise;
}

afterEach(() => {
  window.api = originalApi;
  resetState();
});

test("reindex waits for a dirty label save before calling the backend", async () => {
  const calls = [];
  state.classes = [
    { name: "person", color: "#fff" },
    { name: "car", color: "#000" },
  ];
  state.currentFolder = "folder";
  state.images = [{ name: "frame.jpg" }];
  state.loadedIdx = 0;
  state.labels = [{ type: "bbox", class_id: 1, x1: 1, y1: 2, x2: 3, y2: 4 }];
  state.savedSnapshot = "[]";
  window.api = {
    log: {
      error: (...args) => console.error(...args),
      info: () => {},
      warn: () => {},
      debug: () => {},
    },
    classes: {
      save: async () => calls.push("classes.save"),
      reindex: async () => calls.push("reindex") && { removed: 0, files: 1 },
      delete: async () => calls.push("classes.delete") && { removed: 0, files: 1 },
    },
    labels: { save: async (...args) => calls.push(["labels.save", ...args]) },
    folder: {
      onProgress: () => () => {},
      refresh: async () => ({ images: state.images, count: state.images.length }),
    },
  };

  await confirmDelete();
  expect(calls[0][0]).toBe("labels.save");
  expect(calls[1]).toBe("classes.delete");
  expect(state.reindexing).toBe(false);
});

test("a failed label save aborts reindex and preserves class and loaded owner", async () => {
  const calls = [];
  state.classes = [
    { name: "person", color: "#fff" },
    { name: "car", color: "#000" },
  ];
  state.currentFolder = "folder";
  state.images = [{ name: "frame.jpg" }];
  state.loadedIdx = 0;
  state.labels = [{ type: "bbox", class_id: 0, x1: 1, y1: 2, x2: 3, y2: 4 }];
  state.savedSnapshot = "[]";
  window.api = {
    classes: {
      save: async () => calls.push("classes.save"),
      reindex: async () => calls.push("reindex"),
      delete: async () => calls.push("classes.delete"),
    },
    labels: {
      save: async () => {
        throw new Error("disk full");
      },
    },
    folder: { onProgress: () => () => {} },
  };

  await confirmDelete();
  expect(calls.includes("reindex")).toBe(false);
  expect(calls.includes("classes.save")).toBe(false);
  expect(state.classes.length).toBe(2);
  expect(state.loadedIdx).toBe(0);
  expect(state.reindexing).toBe(false);
});

test("a class-file save failure aborts reindex and preserves matching state", async () => {
  let reindexes = 0;
  state.classes = [
    { name: "person", color: "#fff" },
    { name: "car", color: "#000" },
  ];
  state.currentFolder = "folder";
  state.images = [{ name: "frame.jpg" }];
  state.currentIdx = 0;
  state.loadedIdx = 0;
  state.labels = [{ type: "bbox", class_id: 1, x1: 1, y1: 2, x2: 3, y2: 4 }];
  state.savedSnapshot = JSON.stringify(state.labels);
  window.api = {
    log: {
      error: (...args) => console.error(...args),
      info: () => {},
      warn: () => {},
      debug: () => {},
    },
    classes: {
      save: async () => {
        throw new Error("classes.json is read-only");
      },
      reindex: async () => {
        reindexes++;
        return { removed: 0, files: 1 };
      },
      delete: async () => {
        reindexes++;
        throw new Error("classes.json is read-only");
      },
    },
    labels: {
      save: async () => {},
      read: async () => ({ labels: [{ type: "bbox", class_id: 0 }] }),
    },
    stats: { increment: async () => {} },
    imageUrl: () => "http://localhost/frame.jpg",
    folder: {
      onProgress: () => () => {},
      refresh: async () => ({ images: state.images, count: 1 }),
      prefetch: async () => {},
    },
  };

  const pendingDelete = confirmDelete();
  await waitForImageRequest();
  await finishImageLoad();
  await pendingDelete;
  expect(reindexes).toBe(1);
  expect(state.classes.map((c) => c.name)).toStrictEqual(["person", "car"]);
  expect(state.loadedIdx).toBe(0);
  expect(state.labels[0].class_id).toBe(1);
  expect(state.reindexing).toBe(false);
  let saved;
  window.api.labels.save = async (_name, labels) => {
    saved = labels;
  };
  state.labels[0].x1 = 2;
  state.savedSnapshot = "[]";
  await saveLabels();
  expect(saved[0].class_id).toBe(1);
});

test("an in-flight save drains before reindex and captures each image snapshot", async () => {
  let release;
  const gate = new Promise((resolve) => {
    release = resolve;
  });
  const saves = [];
  state.images = [{ name: "frame.jpg" }];
  state.loadedIdx = 0;
  state.labels = [{ class_id: 0 }];
  state.savedSnapshot = "[]";
  window.api = {
    labels: {
      save: async (name, labels) => {
        saves.push([name, labels]);
        await gate;
      },
    },
  };

  const first = saveLabels();
  state.labels = [{ class_id: 1 }];
  const second = saveLabels();
  await Promise.resolve();
  expect(saves[0][1]).toStrictEqual([{ class_id: 0 }]);
  release();
  await Promise.all([first, second]);
  expect(saves.map(([, labels]) => labels)).toStrictEqual([[{ class_id: 0 }], [{ class_id: 1 }]]);
});

test("a rejected reindex clears the guard and keeps the disk-backed image owner", async () => {
  let reindexes = 0;
  let labelSaves = 0;
  state.classes = [
    { name: "person", color: "#fff" },
    { name: "car", color: "#000" },
  ];
  state.currentFolder = "folder";
  state.images = [{ name: "frame.jpg" }];
  state.currentIdx = 0;
  state.loadedIdx = 0;
  state.labels = [{ type: "bbox", class_id: 1, x1: 1, y1: 2, x2: 3, y2: 4 }];
  state.savedSnapshot = JSON.stringify(state.labels);
  window.api = {
    classes: {
      save: async () => {},
      reindex: async () => {
        reindexes++;
        throw new Error("reindex failed");
      },
      delete: async () => {
        reindexes++;
        throw new Error("reindex failed");
      },
    },
    labels: {
      save: async () => {
        labelSaves++;
      },
    },
    folder: {
      onProgress: () => () => {},
      refresh: async () => ({ images: state.images, count: 1 }),
    },
  };

  await confirmDelete();
  expect(reindexes).toBe(1);
  expect(labelSaves).toBe(0);
  expect(state.classes.length).toBe(2);
  expect(state.loadedIdx).toBe(0);
  expect(state.reindexing).toBe(false);
});

test("class deletion refuses to start while auto-labeling is running", async () => {
  let reindexes = 0;
  state.classes = [
    { name: "person", color: "#fff" },
    { name: "car", color: "#000" },
  ];
  state.currentFolder = "folder";
  state.aiRunning = true;
  window.api = {
    classes: {
      reindex: async () => {
        reindexes++;
      },
      delete: async () => {
        reindexes++;
      },
    },
    folder: { onProgress: () => () => {} },
  };

  await confirmDelete();
  expect(reindexes).toBe(0);
  expect(state.classes.length).toBe(2);
  expect(state.reindexing).toBe(false);
});

test("reindex guard stays set through class save and disk refresh", async () => {
  let releaseClasses;
  let releaseRefresh;
  const classesGate = new Promise((resolve) => {
    releaseClasses = resolve;
  });
  const refreshGate = new Promise((resolve) => {
    releaseRefresh = resolve;
  });
  let releaseRead;
  const readGate = new Promise((resolve) => {
    releaseRead = resolve;
  });
  const phases = [];
  state.classes = [
    { name: "person", color: "#fff" },
    { name: "car", color: "#000" },
  ];
  state.currentFolder = "folder";
  state.currentIdx = 0;
  state.images = [{ name: "frame.jpg" }];
  state.loadedIdx = 0;
  state.labels = [{ class_id: 1 }];
  state.savedSnapshot = JSON.stringify(state.labels);
  window.api = {
    log: {
      error: (...args) => console.error(...args),
      info: () => {},
      warn: () => {},
      debug: () => {},
    },
    classes: {
      reindex: async () => ({ removed: 0, files: 1 }),
      delete: async () => ({ removed: 0, files: 1 }),
      save: async () => {
        phases.push(["classes.save", state.reindexing]);
        await classesGate;
      },
    },
    labels: {
      save: async () => {},
      read: async () => {
        await readGate;
        return { labels: [{ class_id: 0 }] };
      },
    },
    stats: { increment: async () => {} },
    imageUrl: () => "http://localhost/frame.jpg",
    folder: {
      onProgress: () => () => {},
      refresh: async () => {
        phases.push(["refresh.start", state.reindexing]);
        await refreshGate;
        return { images: state.images, count: 1 };
      },
      prefetch: async () => {},
    },
  };

  const pendingClassesSave = saveClasses();
  const pending = confirmDelete();
  await new Promise((resolve) => setImmediate(resolve));
  expect(state.reindexing).toBe(true);
  releaseClasses();
  await pendingClassesSave;
  await new Promise((resolve) => setImmediate(resolve));
  expect(state.reindexing).toBe(true);
  releaseRefresh();
  let settled = false;
  pending.then(() => {
    settled = true;
  });
  await waitForImageRequest();
  const imageLoad = finishImageLoad();
  await new Promise((resolve) => setImmediate(resolve));
  expect(state.reindexing).toBe(true);
  expect(settled).toBe(false);
  releaseRead();
  await imageLoad;
  await pending;
  expect(phases).toStrictEqual([
    ["classes.save", false],
    ["refresh.start", true],
  ]);
  expect(state.reindexing).toBe(false);
  expect(state.loadedIdx).toBe(0);
  expect(state.labels[0].class_id).toBe(0);
});
