// Maps the generated Wails bindings onto window.api, the only surface the
// renderer talks to. index.html loads this before app.js.
import { Service } from "./bindings/labellabs-backend/cmd/labellabs-wails/index.js";
import { Clipboard, Events, Window } from "/wails/runtime.js";
import type { CancellablePromise } from "/wails/runtime.js";
import type { Options as ExportOptions } from "./bindings/labellabs-backend/internal/export/models.js";
import type {
  AutostartSetResult,
  AutostartStatus,
  BatchPredictResult,
  BatchProgressEvent,
  BatchLabelSave,
  ClearLabelsResult,
  ContextMenuAction,
  ExportPreviewResult,
  ExportProgressEvent,
  ExportRunResult,
  GpuReport,
  InstallEvent,
  Label,
  LabelsResult,
  LabelsSaveResult,
  ModelLoadResult,
  OkResult,
  OpenDataFolderResult,
  PredictResult,
  Resources,
  SettingsSnapshot,
  TaskProgress,
  ThumbsResult,
  TierInstallResult,
  TierSelectionResult,
} from "./core/types.js";

const SLOW_CALL_MS = 50;
const DROP_WAIT_MS = 5000;

// Timing logs carry only a known error code, never the message: messages can
// contain local paths, and the log file is meant to be shareable.
function errorCode(error: unknown): string {
  const text =
    error && typeof error === "object"
      ? `${String(Reflect.get(error, "code") || "")} ${String(Reflect.get(error, "message") || "")}`
      : "";
  return (
    text.match(
      /\b(model_not_found|no_model_loaded|ai_busy|ai_cancelled|bad_image|image_not_found)\b/,
    )?.[1] || "unknown"
  );
}

function recordTiming(name: string, elapsed: number, ok: boolean, error?: unknown) {
  const level = ok ? (elapsed > SLOW_CALL_MS ? "INFO" : "DEBUG") : "ERROR";
  const result = ok ? "ok" : `error=${errorCode(error)}`;
  try {
    Promise.resolve(Service.LogWrite(level, "IPC", `wails.${name} ${elapsed}ms ${result}`)).catch(
      () => {},
    );
  } catch {
    // Logging must not alter the API contract.
  }
}

async function timed<A extends unknown[], R>(
  name: string,
  fn: (...args: A) => R | PromiseLike<R>,
  ...args: A
): Promise<R> {
  const started = Date.now();
  try {
    const result = await fn(...args);
    recordTiming(name, Date.now() - started, true);
    return result;
  } catch (error) {
    recordTiming(name, Date.now() - started, false, error);
    throw error;
  }
}

const call =
  <A extends unknown[], R>(name: string, fn: (...args: A) => PromiseLike<R>) =>
  (...args: A): Promise<R> =>
    timed(`service.${name}`, fn, ...args);
// The bindings type Go's map[string]any results as untyped maps; callAs<T>()
// supplies the shape the Go handler actually returns.
const callAs =
  <T>() =>
  <A extends unknown[]>(name: string, fn: (...args: A) => PromiseLike<unknown>) =>
  (...args: A) =>
    timed(`service.${name}`, fn, ...args) as Promise<T>;
const native =
  <A extends unknown[]>(name: string, fn: (...args: A) => PromiseLike<string>) =>
  async (...args: A): Promise<string | null> =>
    (await timed(`native.${name}`, fn, ...args)) || null;
const on =
  <T>(channel: string) =>
  (callback: (data: T) => void) =>
    Events.On(channel, (event) => callback(event.data));

// The browser never sees real file paths, so a drop is resolved by pairing the
// DOM drop event with the host's app:file-drop event, whichever arrives first.
const droppedPaths: string[] = [];
const dropWaiters: ((path: string) => void)[] = [];
Events.On("app:file-drop", (event) => {
  const path = typeof event.data === "string" ? event.data : "";
  const waiter = dropWaiters.shift();
  if (waiter) waiter(path);
  else if (path) droppedPaths.push(path);
});

function waitForDroppedPath(): Promise<string> {
  return new Promise((resolve) => {
    const receive = (path: string) => {
      clearTimeout(timer);
      resolve(path);
    };
    const timer = setTimeout(() => {
      const index = dropWaiters.indexOf(receive);
      if (index >= 0) dropWaiters.splice(index, 1);
      resolve("");
    }, DROP_WAIT_MS);
    dropWaiters.push(receive);
  });
}

async function nextDroppedPath(): Promise<string | null> {
  const path = droppedPaths.shift() || (await waitForDroppedPath());
  return path ? timed("native.resolveDrop", Service.ResolveDrop, path) : null;
}

const log = (level: string) => (category: string, message: string) =>
  Service.LogWrite(level, category, message) as CancellablePromise<OkResult>;

// Go fills any option left out of the request with its default.
const api = {
  app: {
    version: () => timed("app.version", Service.Version),
    platform: () => timed("app.platform", Service.Platform),
    checkForUpdate: () => timed("app.checkForUpdate", Service.CheckForUpdate),
    openReleaseUrl: callAs<OkResult>()("app.openReleaseUrl", Service.OpenReleaseURL),
    openDataFolder: Service.OpenDataFolder as () => CancellablePromise<OpenDataFolderResult>,
    onMenuAction: on<string>("menu:action"),
    onContextMenuAction: on<ContextMenuAction>("contextmenu:action"),
    onCloseRequested: on<void>("app:close-requested"),
    onSuspend: on<void>("app:suspend"),
    onResume: on<void>("app:resume"),
    setFolderOpen: (open: boolean) => timed("app.setFolderOpen", Service.SetFolderOpen, !!open),
    window: {
      minimise: () => timed("window.minimise", Window.Minimise),
      toggleMaximise: () => timed("window.toggleMaximise", Window.ToggleMaximise),
      isMaximised: () => timed("window.isMaximised", Window.IsMaximised),
      close: () => timed("window.close", Window.Close),
    },
    quitConfirmed: () => timed("app.quitConfirmed", Service.QuitConfirmed),
    copyText: (text: string) => timed("app.copyText", Clipboard.SetText, String(text)),
    autostart: {
      status: callAs<AutostartStatus>()("autostart.status", Service.AutostartStatus),
      set: (enabled: boolean): Promise<AutostartSetResult> =>
        timed(
          "service.autostart.set",
          Service.AutostartSet,
          !!enabled,
        ) as Promise<AutostartSetResult>,
    },
  },
  folder: {
    pick: native("pickDirectory", Service.PickDirectory),
    open: call("folder.open", Service.FolderOpen),
    refresh: call("folder.refresh", Service.FolderRefresh),
    generateEmptyTxt: call("folder.generateEmptyTxt", Service.FolderGenerateEmptyTxt),
    deleteImage: call("folder.deleteImage", Service.FolderDeleteImage),
    resolveDrop: native("resolveDrop", Service.ResolveDrop),
    prefetch: call("folder.prefetch", Service.FolderPrefetch),
    thumbs: callAs<ThumbsResult>()("folder.thumbs", Service.FolderThumbs),
    onProgress: on<TaskProgress>("folder:progress"),
  },
  classes: {
    load: call("classes.load", Service.ClassesLoad),
    save: call("classes.save", Service.ClassesSave),
    delete: call("classes.delete", Service.ClassesDelete),
  },
  labels: {
    read: callAs<LabelsResult>()("labels.read", Service.LabelsRead),
    // The bound Label type requires keypoints on bbox labels; Go decodes a missing
    // keypoints field as an empty slice, so the wire shape is the same.
    save: (imageName: string, labels: Label[], imgW: number, imgH: number) =>
      timed(
        "service.labels.save",
        Service.LabelsSave,
        imageName,
        labels as Parameters<typeof Service.LabelsSave>[1],
        imgW,
        imgH,
      ) as Promise<LabelsSaveResult>,
    saveBatch: (items: BatchLabelSave[], mode: string) =>
      timed(
        "service.labels.saveBatch",
        Service.LabelsSaveBatch,
        items as Parameters<typeof Service.LabelsSaveBatch>[0],
        mode,
      ),
    clearAll: callAs<ClearLabelsResult>()("labels.clearAll", Service.LabelsClearAll),
    onSaveBatchProgress: on<TaskProgress>("labels:saveBatch-progress"),
  },
  ai: {
    status: call("ai.status", Service.AIStatus),
    gpuCheck: callAs<GpuReport>()("ai.gpuCheck", Service.AIGPUCheck),
    installTier: callAs<TierInstallResult>()("ai.installTier", Service.AIInstallTier),
    selectTier: callAs<TierSelectionResult>()("ai.selectTier", Service.AISelectTier),
    uninstallTier: callAs<TierSelectionResult>()("ai.uninstallTier", Service.AIUninstallTier),
    installCancel: call("ai.installCancel", Service.AIInstallCancel),
    installConverter: callAs<OkResult>()("ai.installConverter", Service.AIInstallConverter),
    uninstallConverter: callAs<OkResult>()("ai.uninstallConverter", Service.AIUninstallConverter),
    pickModel: native("pickModel", Service.PickModel),
    loadModel: callAs<ModelLoadResult>()("ai.loadModel", Service.AILoadModel),
    predict: callAs<PredictResult>()("ai.predict", Service.AIPredict),
    predictBatch: (confidence: number, skipLabeled = true) =>
      timed(
        "service.ai.predictBatch",
        Service.AIPredictBatch,
        confidence,
        skipLabeled,
      ) as Promise<BatchPredictResult>,
    onInstallEvent: on<InstallEvent>("ai:install-event"),
    onBatchProgress: on<BatchProgressEvent>("ai:batch-progress"),
  },
  exportDataset: {
    pickOutput: native("pickOutput", Service.PickOutput),
    preview: (
      valRatio: number,
      upTo?: string,
      options: Partial<ExportOptions> = {},
    ): Promise<ExportPreviewResult> =>
      timed(
        "service.export.preview",
        Service.ExportPreview,
        valRatio,
        upTo || "",
        options as ExportOptions,
      ),
    run: (
      outputPath: string,
      valRatio: number,
      upTo?: string,
      options: Partial<ExportOptions> = {},
    ): Promise<ExportRunResult> =>
      timed(
        "service.export.run",
        Service.ExportRun,
        outputPath,
        valRatio,
        upTo || "",
        options as ExportOptions,
      ),
    onProgress: on<ExportProgressEvent>("export:progress"),
  },
  stats: {
    get: () => timed("stats.get", Service.StatsGet),
    increment: (deltas: Record<string, number>) =>
      timed("stats.increment", Service.StatsIncrement, deltas),
  },
  settings: {
    get: callAs<SettingsSnapshot>()("settings.get", Service.SettingsGet),
    setResources: (resources: Resources) =>
      timed(
        "service.settings.setResources",
        Service.SettingsSetResources,
        resources,
      ) as Promise<SettingsSnapshot>,
  },
  log: {
    info: log("INFO"),
    warn: log("WARN"),
    error: log("ERROR"),
    debug: log("DEBUG"),
  },
  imageUrl: (imageName: string) => `/img/${encodeURIComponent(imageName)}`,
  pathForFile: () => nextDroppedPath(),
};

export type Api = typeof api;

window.api = api;
