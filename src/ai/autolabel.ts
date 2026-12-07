import { rlog, errorText, errorMessage } from "../core/log.js";
import { state } from "../core/state.js";
import {
  byId,
  formatNumber,
  icon,
  toast,
  confirmDialog,
  aiErrorMessage,
  escapeHtml,
  megabytes,
  percent,
  plural,
  openModal,
  closeModal,
  whileSubscribed,
} from "../core/ui.js";
import { readStored, writeStored } from "../core/storage.js";
import type { AiClassTarget, InstallEvent, Label } from "../core/types.js";
import { clampLabel } from "../canvas/geometry.js";
import { saveHistory, labelsEdited, loadImage } from "../labels/store.js";
import { refreshFolderState } from "../folder/open.js";
import { renderAiTiers } from "../settings/panel.js";

const RECENT_MODELS_KEY = "as-recent-models";
const RECENT_MODELS_MAX = 5;

interface RecentModel {
  path: string;
  name: string;
  ts: number;
}

const runBtn = byId<HTMLButtonElement>("ai-run-btn");
const modelStatus = byId("model-status");
const progressFill = byId("ai-progress-fill");
const progressText = byId("ai-progress-text");
const resultBox = byId("ai-result-box");

// The active tier changed under the loaded model; make the user load it again.
export function clearLoadedModel() {
  modelStatus.style.display = "none";
  runBtn.disabled = true;
}

byId("auto-label-btn").onclick = async () => {
  openModal("auto-label-modal");
  renderRecentModels();
  // Offer stopping the Windows ML accelerator only while it is active.
  try {
    const { active_tier: tier } = await window.api.ai.status();
    byId("auto-label-reset-btn").style.display = tier === "winml" ? "" : "none";
  } catch {
    // The button simply stays as it was.
  }
};

byId("auto-label-reset-btn").onclick = async () => {
  const { active_tier: tier } = await window.api.ai.status();
  if (tier !== "winml") return;
  const answer = await confirmDialog({
    title: "Stop using Windows ML?",
    message: "Switch back to CPU? You can turn Windows ML on again in Settings.",
    ok: "Stop using",
    danger: true,
  });
  if (!answer.ok) return;
  try {
    await window.api.ai.uninstallTier(tier);
    closeModal("auto-label-modal");
    openModal("settings-modal");
    await renderAiTiers();
    toast("Windows ML stopped", "success");
  } catch (e) {
    toast(errorMessage(e) || "Could not stop Windows ML", "error");
  } finally {
    clearLoadedModel();
  }
};

const confidenceSlider = byId<HTMLInputElement>("confidence-slider");
confidenceSlider.addEventListener("input", () => {
  byId("confidence-value").textContent = parseFloat(confidenceSlider.value).toFixed(2);
});

// Newest first, one entry per path (compared case-insensitively, as Windows
// paths are), at most `max` entries.
export function updateRecentModels(
  list: RecentModel[],
  item: RecentModel,
  max: number,
): RecentModel[] {
  const path = item.path.toLowerCase();
  return [item, ...list.filter((recent) => recent.path.toLowerCase() !== path)].slice(0, max);
}

function isRecentModel(value: unknown): value is RecentModel {
  if (!value || typeof value !== "object") return false;
  const { path, name, ts }: Record<string, unknown> = { ...value };
  return typeof path === "string" && typeof name === "string" && Number.isFinite(ts);
}

function loadRecentModels(): RecentModel[] {
  const models = readStored(RECENT_MODELS_KEY, []);
  if (!Array.isArray(models)) return [];
  return models.filter(isRecentModel);
}

function pushRecentModel(modelPath: string, name: string) {
  const models = updateRecentModels(
    loadRecentModels(),
    { path: modelPath, name, ts: Date.now() },
    RECENT_MODELS_MAX,
  );
  writeStored(RECENT_MODELS_KEY, models);
}

function renderRecentModels() {
  const models = loadRecentModels();
  byId("recent-models").style.display = models.length ? "" : "none";
  byId("recent-models-list").innerHTML = models
    .map(
      (m, i) => `
        <button type="button" class="recent-model" data-i="${i}" title="${escapeHtml(m.path)}">
          <span class="recent-model-name">${escapeHtml(m.name)}</span>
          <span class="recent-model-time">${escapeHtml(new Date(m.ts).toLocaleString())}</span>
        </button>`,
    )
    .join("");
}

byId("recent-models-list").addEventListener("click", (e) => {
  const button =
    e.target instanceof window.Element ? e.target.closest<HTMLElement>(".recent-model") : null;
  const model = button && loadRecentModels()[Number(button.dataset.i)];
  if (model) loadModel(model.path, model.name);
});

function fileName(path: string) {
  return path.split(/[/\\]/).pop() ?? path;
}

function setModelStatus(kind: string, text: string) {
  modelStatus.style.display = "block";
  modelStatus.className = `model-status${kind ? ` ${kind}` : ""}`;
  modelStatus.innerHTML = text
    ? `${icon(kind === "error" ? "alert" : "model")} <span>${escapeHtml(text)}</span>`
    : "";
}

// A .pt is converted to ONNX first, downloading the converter if needed.
function converterProgress(event: InstallEvent) {
  if (event.stage !== "converter") return;
  if (event.type === "done") {
    setModelStatus("", "Converting model to ONNX…");
  } else if (event.type === "progress") {
    const size =
      event.bytes !== undefined && event.bytes > 0 ? ` ${megabytes(event.bytes)} MB` : "";
    setModelStatus(
      "",
      event.total !== undefined && event.total > 0
        ? `Downloading model converter… ${event.pct}%`
        : `Downloading model converter…${size}`,
    );
  }
}

async function loadModel(modelPath: string, displayName = fileName(modelPath)) {
  const isPT = modelPath.toLowerCase().endsWith(".pt");
  if (isPT) {
    const answer = await confirmDialog({
      title: "Convert PyTorch model?",
      message:
        ".pt files can run code when opened. Only continue if this model came from a source you trust. Label Labs will convert it locally and store the ONNX model.",
      ok: "Convert and load",
      danger: true,
    });
    if (!answer.ok) return;
  }
  setModelStatus("", isPT ? "Converting model to ONNX…" : "Loading model…");
  byId("model-name-display").textContent = displayName;
  const unsubscribe = isPT ? window.api.ai.onInstallEvent(converterProgress) : () => {};
  try {
    const data = await whileSubscribed(unsubscribe, () => window.api.ai.loadModel(modelPath));
    const format = isPT ? "PT → ONNX · " : data.format === "onnx" ? "ONNX · " : "";
    setModelStatus("success", "");
    modelStatus.innerHTML = `${icon("check")} Model loaded · ${format}Device: <strong>${escapeHtml(data.device_name)}</strong> · Classes: ${formatNumber(data.class_names.length)}`;
    state.modelLoaded = true;
    // Default mapping: model class i → project class i if it exists, else 0.
    state.aiClassNames = data.class_names || [];
    state.aiClassMap = Object.fromEntries(
      state.aiClassNames.map((_, i) => [i, i < state.classes.length ? i : 0]),
    );
    renderClassMap();
    runBtn.disabled = false;
    pushRecentModel(data.model_path || modelPath, isPT ? `${displayName} → ONNX` : displayName);
    renderRecentModels();
  } catch (err) {
    setModelStatus("error", aiErrorMessage(err));
    state.modelLoaded = false;
    runBtn.disabled = true;
  }
}

byId("model-browse-btn").onclick = async () => {
  const picked = await window.api.ai.pickModel();
  if (picked) loadModel(picked);
};

// Which project class each model class lands in, or "skip" to drop it.

byId("ai-advanced-toggle").onclick = () => {
  const advanced = byId("ai-advanced");
  const show = advanced.style.display === "none";
  advanced.style.display = show ? "block" : "none";
  if (show) renderClassMap(); // project classes may have changed since
};

function classMapOptions(selected: AiClassTarget | undefined) {
  const options = state.classes.map(
    (c, i) =>
      `<option value="${i}" ${i === selected ? "selected" : ""}>${i} · ${escapeHtml(c.name)}</option>`,
  );
  options.push(
    `<option value="skip" ${selected === "skip" ? "selected" : ""}>Skip (don't import)</option>`,
  );
  return options.join("");
}

function renderClassMap() {
  const wrap = byId("ai-classmap");
  const empty = !state.aiClassNames.length || !state.classes.length;
  byId("ai-classmap-empty").style.display = empty ? "block" : "none";
  wrap.innerHTML = empty
    ? ""
    : state.aiClassNames
        .map(
          (name, i) => `
    <div class="classmap-row">
      <span class="classmap-from" title="model class ${i}">${i} · ${escapeHtml(name)}</span>
      <span class="classmap-arrow">${icon("arrow-right")}</span>
      <select class="classmap-to" data-model="${i}">${classMapOptions(state.aiClassMap[i])}</select>
    </div>`,
        )
        .join("");
}

byId("ai-classmap").addEventListener("change", (e) => {
  const select =
    e.target instanceof window.Element ? e.target.closest<HTMLSelectElement>(".classmap-to") : null;
  if (!select) return;
  state.aiClassMap[Number(select.dataset.model)] =
    select.value === "skip" ? "skip" : Number(select.value);
});

function applyClassMap(labels: Label[] | null | undefined, width: number, height: number) {
  const out: Label[] = [];
  for (const a of labels || []) {
    const target = Object.hasOwn(state.aiClassMap, a.class_id)
      ? state.aiClassMap[a.class_id]
      : a.class_id;
    if (target !== "skip") out.push(clampLabel({ ...a, class_id: target }, width, height));
  }
  return out;
}

function remainingTime(done: number, total: number, ipps: number | undefined) {
  if (done >= total) return "";
  if (done <= 0 || ipps === undefined || !Number.isFinite(ipps) || ipps <= 0)
    return " · ETA estimating…";
  const seconds = Math.ceil((total - done) / ipps);
  if (!Number.isFinite(seconds)) return " · ETA estimating…";
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  const duration = hours
    ? `${formatNumber(hours)}h ${minutes}m`
    : minutes
      ? `${minutes}m ${seconds % 60}s`
      : `${seconds}s`;
  return ` · ETA ${duration}`;
}

function setProgress(fraction?: number | null, text?: string | null) {
  if (fraction != null) progressFill.style.width = percent(Math.min(fraction, 1), 1, 1);
  if (text != null) progressText.textContent = text;
}

// Best-effort usage stat; never blocks or fails the labeling run.
function countAutoLabeled(n: number) {
  if (n > 0) window.api.stats.increment({ auto_labeled: n }).catch(() => {});
}

// Predictions are appended to the current image's labels as a normal,
// undoable edit.
async function labelCurrentImage(confidence: number) {
  if (state.currentIdx < 0) throw new Error("No image selected");
  const name = state.images[state.currentIdx].name;
  setProgress(0.5, `Processing ${name}…`);
  const data = await window.api.ai.predict(name, confidence);
  const labels = applyClassMap(data.labels, state.imgWidth, state.imgHeight);
  saveHistory();
  state.labels.push(...labels);
  setProgress(1);
  labelsEdited();
  countAutoLabeled(1);
  return `Added ${plural(labels.length, "label")}`;
}

// "all" skips images that already have a .txt; "all-force" relabels every
// image, merging new detections on top of the existing labels on save.
async function labelFolder(confidence: number, mode: string) {
  setProgress(0, "Preparing…");
  const data = await whileSubscribed(
    window.api.ai.onBatchProgress(({ done, total, current, ipps }) => {
      const rate =
        ipps !== undefined && Number.isFinite(ipps) && ipps > 0
          ? ` · ${ipps.toFixed(1)} img/s`
          : "";
      const timing = rate + remainingTime(done, total, ipps);
      let text = `Working through ${formatNumber(total)} images…${timing}`;
      if (current)
        text = `Processing ${formatNumber(done + 1)}/${formatNumber(total)} — ${current}${timing}`;
      else if (done === total) text = `Saving ${formatNumber(total)} results…`;
      setProgress(total > 0 ? done / total : null, text);
    }),
    () => window.api.ai.predictBatch(confidence, mode !== "all-force"),
  );

  // One batch save rather than a round-trip per image.
  const items = (data.items || []).map((item) => ({
    image_name: item.image_name,
    image_width: item.image_width,
    image_height: item.image_height,
    labels: applyClassMap(item.labels, item.image_width, item.image_height),
  }));
  setProgress(null, `Saving ${formatNumber(items.length)} results…`);
  const saved = await whileSubscribed(
    window.api.labels.onSaveBatchProgress(({ done, total, current }) => {
      let text = null;
      if (current && done < total)
        text = `Saving ${formatNumber(done)}/${formatNumber(total)} — ${current}`;
      else if (done === total) text = "Done";
      setProgress(total > 0 ? done / total : null, text);
    }),
    () => window.api.labels.saveBatch(items, mode),
  );
  setProgress(1, "Done");
  countAutoLabeled(items.length);
  await refreshFolderState();
  if (state.currentIdx >= 0) loadImage(state.currentIdx); // show the new boxes
  return `Processed ${formatNumber(items.length)} of ${data.total == null ? "?" : formatNumber(data.total)} images · ${formatNumber(saved.total_labels)} labels added`;
}

runBtn.onclick = async () => {
  if (state.reindexing) {
    toast("Wait for class renumbering to finish", "error");
    return;
  }
  if (state.aiRunning) return;
  state.aiRunning = true;
  const confidence = parseFloat(confidenceSlider.value);
  // One mode radio is always checked in the markup.
  const mode = document.querySelector<HTMLInputElement>('input[name="ai-mode"]:checked')!.value;
  rlog.info("AI", `Auto-label started: mode=${mode} confidence=${confidence}`);
  byId("ai-progress-area").style.display = "block";
  resultBox.style.display = "none";
  runBtn.disabled = true;
  try {
    const summary =
      mode === "current"
        ? await labelCurrentImage(confidence)
        : await labelFolder(confidence, mode);
    resultBox.className = "success";
    resultBox.innerHTML = `${icon("check")} ${escapeHtml(summary)}`;
    toast("Auto-labeling complete", "success");
    rlog.info("AI", `Auto-label complete: mode=${mode}`);
  } catch (e) {
    rlog.error("AI", `Auto-label failed: ${errorText(e)}`);
    resultBox.className = "error";
    resultBox.innerHTML = `${icon("alert")} ${escapeHtml(aiErrorMessage(e))}`;
  } finally {
    resultBox.style.display = "block";
    byId("ai-progress-area").style.display = "none";
    state.aiRunning = false;
    runBtn.disabled = !state.modelLoaded;
  }
};
