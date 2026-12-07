import { expect, test } from "bun:test";
import { Transpiler } from "bun";
import fs from "node:fs";

// Wails binds methods by FNV-32a of "main.Service.<Method>"; a stale ID fails
// only at runtime with an unknown-method error.
function fnv32a(text) {
  let hash = 0x811c9dc5;
  for (const byte of Buffer.from(text, "utf8")) hash = Math.imul(hash ^ byte, 0x01000193) >>> 0;
  return hash;
}

test("generated bindings match the Go Service methods and their IDs", () => {
  const bindings = fs.readFileSync(
    "src/bindings/labellabs-backend/cmd/labellabs-wails/service.ts",
    "utf8",
  );
  const dir = "backend/cmd/labellabs-wails";
  const goMethods = fs
    .readdirSync(dir)
    .filter((file) => file.endsWith(".go") && !file.endsWith("_test.go"))
    .flatMap((file) => [
      ...fs.readFileSync(`${dir}/${file}`, "utf8").matchAll(/^func \(s \*Service\) ([A-Z]\w*)\(/gm),
    ])
    .map((match) => match[1])
    .sort();
  const bound = [...bindings.matchAll(/export function (\w+)\(.*\{\s*return \$Call\.ByID\((\d+)/g)];
  expect(bound.map(([, name]) => name).sort()).toStrictEqual(goMethods);
  for (const [, name, id] of bound) expect(Number(id)).toBe(fnv32a(`main.Service.${name}`));
});

test("Wails adapter exposes the window.api contract", async () => {
  const source = fs.readFileSync("src/api.ts", "utf8");
  const generatedService = fs.readFileSync(
    "src/bindings/labellabs-backend/cmd/labellabs-wails/service.ts",
    "utf8",
  );
  // An adapter call to a missing export only fails when the user reaches it, as
  // "fn is not a function"; the test above pins each export's ID.
  const exported = new Set(
    [...generatedService.matchAll(/^export function (\w+)\(/gm)].map(([, name]) => name),
  );
  for (const [, name] of source.matchAll(/\bService\.(\w+)/g))
    expect(exported.has(name)).toBeTruthy();
  const calls = [],
    timingLogs = [],
    listeners = new Map(),
    native = {};
  const Service = {
    ...Object.fromEntries(
      [
        "FolderOpen",
        "FolderRefresh",
        "FolderGenerateEmptyTxt",
        "FolderDeleteImage",
        "FolderPrefetch",
        "FolderThumbs",
        "ClassesLoad",
        "ClassesSave",
        "ClassesDelete",
        "LabelsRead",
        "LabelsSave",
        "LabelsSaveBatch",
        "LabelsClearAll",
        "AIStatus",
        "AIGPUCheck",
        "AIInstallTier",
        "AISelectTier",
        "AIUninstallTier",
        "AIInstallCancel",
        "AIInstallConverter",
        "AIUninstallConverter",
        "AILoadModel",
        "AIPredict",
        "AIPredictBatch",
        "ExportPreview",
        "ExportRun",
        "SetFolderOpen",
        "QuitConfirmed",
        "AutostartStatus",
        "AutostartSet",
        "SettingsGet",
        "SettingsSetResources",
        "CheckForUpdate",
        "OpenReleaseURL",
      ].map((name) => [
        name,
        async (...args) => {
          calls.push([name, args]);
          if (args.includes("trigger-secret")) {
            const error = new Error("model_not_found C:\\private\\model.pt");
            error.code = "model_not_found";
            throw error;
          }
          return {};
        },
      ]),
    ),
    Version: async () => "1",
    Platform: async () => ({}),
  };
  for (const name of ["PickDirectory", "ResolveDrop", "PickModel", "PickOutput"])
    Service[name] = async (...args) => {
      native[name] = args;
      return name === "ResolveDrop" ? args[0] : "";
    };
  for (const name of ["StatsGet", "StatsIncrement", "LogWrite", "OpenDataFolder"])
    Service[name] = (...args) => {
      native[name] = args;
      if (name === "LogWrite") timingLogs.push(args);
    };
  const Events = {
    On: (channel, cb) => {
      listeners.set(channel, cb);
      return () => listeners.delete(channel);
    },
  };
  const Clipboard = {
    SetText: async (text) => {
      native.ClipboardSetText = [text];
    },
  };
  const code = new Transpiler({ loader: "ts" })
    .transformSync(source)
    .replace(
      /^import\s+(?:\*\s+as\s+Service|\{\s*Service\s*\})\s+from\s+["'][^"']+["'];?\r?\n?/gm,
      "const Service = globalThis.__Service;\n",
    )
    .replace(
      /^import\s+(?:\*\s+as\s+Events|\{\s*(?:Clipboard,\s*)?Events(?:,\s*Window)?\s*\})\s+from\s+["'][^"']+["'];?\r?\n?/gm,
      "const Events = globalThis.__Events;\nconst Clipboard = globalThis.__Clipboard;\nconst Window = globalThis.__Window;\n",
    );
  globalThis.__Service = Service;
  globalThis.__Events = Events;
  globalThis.__Clipboard = Clipboard;
  globalThis.__Window = {};
  // The adapter assigns window.api; point window at globalThis only while it
  // loads, since a single-process run shares the jsdom window with other files.
  const previousWindow = globalThis.window;
  globalThis.window = globalThis;
  try {
    await import(`data:text/javascript;base64,${Buffer.from(code).toString("base64")}`);
  } finally {
    globalThis.window = previousWindow;
  }
  const api = globalThis.api;
  expect(await api.app.version()).toBe("1");
  expect(Object.keys(api).sort()).toStrictEqual([
    "ai",
    "app",
    "classes",
    "exportDataset",
    "folder",
    "imageUrl",
    "labels",
    "log",
    "pathForFile",
    "settings",
    "stats",
  ]);
  const expected = {
    app: [
      "autostart",
      "checkForUpdate",
      "copyText",
      "onCloseRequested",
      "onContextMenuAction",
      "onMenuAction",
      "onResume",
      "onSuspend",
      "openDataFolder",
      "openReleaseUrl",
      "platform",
      "quitConfirmed",
      "setFolderOpen",
      "version",
      "window",
    ],
    folder: [
      "deleteImage",
      "generateEmptyTxt",
      "onProgress",
      "open",
      "pick",
      "prefetch",
      "refresh",
      "resolveDrop",
      "thumbs",
    ],
    classes: ["delete", "load", "save"],
    labels: ["clearAll", "onSaveBatchProgress", "read", "save", "saveBatch"],
    ai: [
      "gpuCheck",
      "installCancel",
      "installConverter",
      "installTier",
      "loadModel",
      "onBatchProgress",
      "onInstallEvent",
      "pickModel",
      "predict",
      "predictBatch",
      "selectTier",
      "status",
      "uninstallConverter",
      "uninstallTier",
    ],
    exportDataset: ["onProgress", "pickOutput", "preview", "run"],
    settings: ["get", "setResources"],
    stats: ["get", "increment"],
    log: ["debug", "error", "info", "warn"],
  };
  for (const [group, keys] of Object.entries(expected))
    expect(Object.keys(api[group]).sort()).toStrictEqual(keys.sort());
  expect(api.imageUrl("a b.jpg")).toBe("/img/a%20b.jpg");
  const cases = [
    [api.folder.open, ["p"], "FolderOpen"],
    [api.folder.refresh, [], "FolderRefresh"],
    [api.folder.generateEmptyTxt, [], "FolderGenerateEmptyTxt"],
    [api.folder.deleteImage, ["x"], "FolderDeleteImage"],
    [api.folder.prefetch, [1], "FolderPrefetch"],
    [api.folder.thumbs, [["x"]], "FolderThumbs"],
    [api.classes.load, [], "ClassesLoad"],
    [api.classes.save, [[]], "ClassesSave"],
    [api.classes.delete, [1, []], "ClassesDelete"],
    [api.labels.read, ["x", 1, 1], "LabelsRead"],
    [api.labels.save, ["x", [], 1, 1], "LabelsSave"],
    [api.labels.saveBatch, [[], "merge"], "LabelsSaveBatch"],
    [api.labels.clearAll, [], "LabelsClearAll"],
    [api.ai.status, [], "AIStatus"],
    [api.ai.gpuCheck, [], "AIGPUCheck"],
    [api.ai.installTier, ["cpu"], "AIInstallTier"],
    [api.ai.selectTier, ["cpu"], "AISelectTier"],
    [api.ai.uninstallTier, ["cpu"], "AIUninstallTier"],
    [api.ai.installCancel, [], "AIInstallCancel"],
    [api.ai.loadModel, ["m"], "AILoadModel"],
    [api.ai.predict, ["x", 0.5], "AIPredict"],
    [api.ai.predictBatch, [0.5, false], "AIPredictBatch"],
    [api.ai.installConverter, [], "AIInstallConverter"],
    [api.ai.uninstallConverter, [], "AIUninstallConverter"],
    [api.app.setFolderOpen, [true], "SetFolderOpen"],
    [api.app.quitConfirmed, [], "QuitConfirmed"],
    [api.app.autostart.status, [], "AutostartStatus"],
    [api.app.autostart.set, [true], "AutostartSet"],
    [api.app.checkForUpdate, [], "CheckForUpdate"],
    [api.app.openReleaseUrl, ["https://github.com/o/r/releases"], "OpenReleaseURL"],
    [api.settings.get, [], "SettingsGet"],
    [
      api.settings.setResources,
      [{ cpuWorkers: 0, memoryLimitMB: 0, gpuDevice: 0 }],
      "SettingsSetResources",
    ],
    [api.exportDataset.preview, [0.1, "x"], "ExportPreview"],
    [api.exportDataset.run, ["out", 0.1, "x"], "ExportRun"],
  ];
  for (const [fn, args, method] of cases) {
    await fn(...args);
    expect(calls.at(-1)[0]).toBe(method);
  }
  const exportOptions = {
    image_format: "png",
    max_dimension: 1280,
    test_ratio: 0.2,
    seed: 0,
    exclude_unlabeled: true,
  };
  await api.exportDataset.preview(0.1, "last.png", exportOptions);
  expect(calls.at(-1)).toEqual(["ExportPreview", [0.1, "last.png", exportOptions]]);
  await api.exportDataset.run("output", 0.1, "last.png", exportOptions);
  expect(calls.at(-1)).toEqual(["ExportRun", ["output", 0.1, "last.png", exportOptions]]);
  const eventCases = [
    [api.app.onMenuAction, "menu:action", "open-folder"],
    [
      api.app.onContextMenuAction,
      "contextmenu:action",
      { menu: "label", action: "delete", data: "2" },
    ],
    [api.app.onCloseRequested, "app:close-requested", undefined],
    [api.app.onSuspend, "app:suspend", undefined],
    [api.app.onResume, "app:resume", undefined],
    [api.folder.onProgress, "folder:progress", { done: 1, total: 2, current: "a.jpg" }],
    [
      api.exportDataset.onProgress,
      "export:progress",
      { done: 1, total: 2, current: "a.jpg", phase: "copying" },
    ],
    [api.ai.onBatchProgress, "ai:batch-progress", { done: 1, total: 2, current: "a.jpg", ipps: 3 }],
    [api.ai.onInstallEvent, "ai:install-event", { type: "progress", bytes: 1, total: 2, pct: 50 }],
    [
      api.labels.onSaveBatchProgress,
      "labels:saveBatch-progress",
      { done: 1, total: 2, current: "a.jpg" },
    ],
  ];
  for (const [subscribe, channel, payload] of eventCases) {
    let received;
    const unsubscribe = subscribe((value) => {
      received = value;
    });
    listeners.get(channel)({ data: payload });
    expect(received).toStrictEqual(payload);
    unsubscribe();
    expect(listeners.has(channel)).toBe(false);
  }
  expect(calls.find(([name]) => name === "SetFolderOpen")[1]).toEqual([true]);
  await api.app.copyText("0 0.5 0.5 0.2 0.2");
  expect(native.ClipboardSetText).toStrictEqual(["0 0.5 0.5 0.2 0.2"]);
  const off = api.folder.onProgress(() => {});
  off();
  expect(listeners.has("folder:progress")).toBe(false);
  const dropped = api.pathForFile({ path: "untrusted-browser-path" });
  listeners.get("app:file-drop")({ data: "C:\\images\\one.jpg" });
  expect(await dropped).toBe("C:\\images\\one.jpg");
  expect(native.ResolveDrop).toStrictEqual(["C:\\images\\one.jpg"]);
  await expect(api.folder.open("trigger-secret")).rejects.toThrow(/model_not_found/);
  expect(source).not.toMatch(/node:|electron/);
  expect(
    timingLogs.some(
      ([level, category, message]) =>
        level === "DEBUG" && category === "IPC" && message.includes("wails.service.folder.open"),
    ),
  ).toBeTruthy();
  expect(
    timingLogs.every(
      ([, , message]) =>
        !String(message).includes("C:\\images\\one.jpg") && !String(message).includes("a b.jpg"),
    ),
  ).toBeTruthy();
  expect(source).toMatch(/SLOW_CALL_MS = 50;/);
  expect(source).toMatch(/elapsed > SLOW_CALL_MS \? "INFO" : "DEBUG"/);
  expect(source).toMatch(/error=\$\{errorCode\(error\)\}/);
  expect(
    timingLogs.some(
      ([level, category, message]) =>
        level === "ERROR" && category === "IPC" && message.includes("error=model_not_found"),
    ),
  ).toBeTruthy();
});
