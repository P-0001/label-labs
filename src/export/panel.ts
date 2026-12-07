import { rlog, errorText, errorMessage } from "../core/log.js";
import type { ExportPreviewResult } from "../core/types.js";
import { state } from "../core/state.js";
import {
  byId,
  formatNumber,
  icon,
  toast,
  escapeHtml,
  percent,
  openModal,
  isModalOpen,
  whileSubscribed,
} from "../core/ui.js";

type PhaseText = (done: number, total: number) => string;

const PHASE_TEXT: Record<string, PhaseText> = {
  listing: (done, total) => `Reading images... ${formatNumber(done)}/${formatNumber(total)}`,
  copying: (done, total) => `Exporting... ${formatNumber(done)}/${formatNumber(total)}`,
  writing_yaml: () => "Writing data.yaml...",
};
const result = byId("export-result");
const preview = byId("export-preview");
const progressBar = byId("export-progress-bar");
const progressFill = byId("export-progress-fill");
const progressText = byId("export-progress-text");
const runButton = byId<HTMLButtonElement>("export-run-btn");
let exporting = false;
let previewRequest = 0;
let previewInFlight: Promise<unknown> | null = null;
const PREVIEW_DEBOUNCE_MS = 200;
let previewTimer: ReturnType<typeof setTimeout> | null = null;

function valPercent(): number {
  return Number(byId<HTMLInputElement>("split-slider").value);
}

function exportOptions() {
  const imageFormat = byId<HTMLSelectElement>("export-image-format").value;
  const maxEdge = byId<HTMLInputElement>("export-max-dimension").value.trim();
  const seed = byId<HTMLInputElement>("export-seed").value.trim();
  const testPercent = Number(byId<HTMLInputElement>("export-test-slider").value);
  if (
    !Number.isFinite(valPercent()) ||
    !Number.isFinite(testPercent) ||
    valPercent() + testPercent >= 100
  ) {
    throw new Error("Validation and test percentages must leave some images for training.");
  }
  if (!seed || !Number.isInteger(Number(seed)) || Number(seed) < 0 || Number(seed) > 4294967295) {
    throw new Error("Split seed must be a whole number between 0 and 4,294,967,295.");
  }
  if (
    imageFormat !== "original" &&
    (!maxEdge ||
      !Number.isInteger(Number(maxEdge)) ||
      Number(maxEdge) < 0 ||
      Number(maxEdge) > 16384)
  ) {
    throw new Error("Maximum image edge must be a whole number between 0 and 16,384.");
  }
  return {
    image_format: imageFormat,
    jpeg_quality: Number(byId<HTMLInputElement>("export-quality").value),
    max_dimension: imageFormat === "original" ? 0 : Number(maxEdge),
    test_ratio: testPercent / 100,
    seed: Number(seed),
    exclude_unlabeled: !byId<HTMLInputElement>("export-include-unlabeled").checked,
  };
}

// The current-image range uses the full folder order, independent of list filters.
function exportUpToName(): string | undefined {
  const range = document.querySelector<HTMLInputElement>('input[name="export-range"]:checked');
  return range?.value === "upto" ? state.images[state.currentIdx]?.name : undefined;
}

function rangeInput(value: "all" | "upto"): HTMLInputElement | null {
  return document.querySelector<HTMLInputElement>(`input[name="export-range"][value="${value}"]`);
}

function syncControls(): void {
  for (const control of document.querySelectorAll<HTMLInputElement | HTMLSelectElement>(
    "#export-options input, #export-options select, #export-range-group input",
  )) {
    control.disabled = exporting;
  }
  const imageFormat = byId<HTMLSelectElement>("export-image-format").value;
  byId<HTMLButtonElement>("export-browse-btn").disabled = exporting;
  byId<HTMLInputElement>("export-quality").disabled = exporting || imageFormat !== "jpeg";
  byId<HTMLInputElement>("export-max-dimension").disabled = exporting || imageFormat === "original";
  const upto = rangeInput("upto");
  if (upto) upto.disabled = exporting || !state.images[state.currentIdx];
  byId("split-value").textContent = `${valPercent()}% val`;
  byId("export-test-value").textContent =
    `${byId<HTMLInputElement>("export-test-slider").value}% test`;
  byId("export-quality-value").textContent = byId<HTMLInputElement>("export-quality").value;
}

function refreshRangeOptions(): void {
  const total = state.images.length;
  const current = state.images[state.currentIdx];
  const upto = rangeInput("upto");
  byId("export-range-all-label").textContent = total
    ? `All images in the folder (${formatNumber(total)})`
    : "All images in the folder";
  const radioOpt = upto?.closest<HTMLElement>(".radio-opt");
  if (radioOpt) radioOpt.style.opacity = current ? "" : "0.5";
  byId("export-range-upto-label").textContent = current
    ? `Up to the current image — ${formatNumber(state.currentIdx + 1)} of ${formatNumber(total)} (${current.name})`
    : "Up to the current image — open an image first";
  const all = rangeInput("all");
  if (!current && all) all.checked = true;
  syncControls();
}

async function updatePreview(): Promise<void> {
  const request = ++previewRequest;
  syncControls();
  runButton.disabled = true;
  if (exporting) return;
  let pending: Promise<ExportPreviewResult> | undefined;
  try {
    const options = exportOptions();
    const upTo = exportUpToName();
    const valRatio = valPercent() / 100;
    // Preview reads every label. Coalesce rapid changes instead of starting
    // another folder-wide IO pool for each slider event.
    if (previewInFlight) {
      await previewInFlight.catch(() => {});
      if (request !== previewRequest || exporting) return;
    }
    pending = window.api.exportDataset.preview(valRatio, upTo, options);
    previewInFlight = pending;
    const p = await pending;
    // Rapid slider changes may finish out of order; show only the latest options.
    if (request !== previewRequest || exporting) return;
    const sep = "&nbsp;·&nbsp;";
    const lines = [
      `Total images: <strong>${formatNumber(p.total)}</strong>${sep}labeled: <strong>${formatNumber(p.labeled)}</strong>${sep}background: <strong>${formatNumber(p.background)}</strong>`,
      `Train: <strong>${formatNumber(p.train)}</strong>${sep}Val: <strong>${formatNumber(p.val)}</strong>${sep}Test: <strong>${formatNumber(p.test ?? 0)}</strong>`,
      `Layout: <strong>images/{train,val,test}</strong> + <strong>labels/{train,val,test}</strong> + <strong>data.yaml</strong>`,
      p.keypoints
        ? `Pose labels: ${formatNumber(p.keypoints)} keypoints per object (shorter poses padded)`
        : p.warning
          ? "Labels copied unchanged"
          : "Detection labels (normalized YOLO boxes)",
    ];
    if (p.warning) lines.push(escapeHtml(p.warning));
    if (upTo) lines.unshift(`Range: up to <strong>${escapeHtml(upTo)}</strong> in folder order`);
    if (p.excluded) lines.push(`${formatNumber(p.excluded)} untouched images excluded`);
    if (!p.val)
      lines.push("No validation split — data.yaml points validation at the training images.");
    if (!p.total)
      lines.push("No eligible images. Label or view images first, or include untouched images.");
    preview.innerHTML = lines.join("<br>");
    runButton.disabled = !p.total;
  } catch (e) {
    if (request === previewRequest) preview.textContent = errorMessage(e) || "Preview failed";
  } finally {
    if (previewInFlight === pending) previewInFlight = null;
  }
}

// Trailing debounce for option edits: a slider drag fires input per pixel and
// each updatePreview rescans every label file in the folder. Only the folder
// read is deferred — syncControls and the run-button disable stay synchronous
// so the controls respond on the keystroke and the button is never clickable
// against a stale preview.
function schedulePreview(): void {
  syncControls();
  runButton.disabled = true;
  // Invalidate any preview already running: it was computed for the old options
  // and must not re-enable the button when it lands inside the debounce window.
  previewRequest++;
  if (previewTimer !== null) clearTimeout(previewTimer);
  previewTimer = setTimeout(() => {
    previewTimer = null;
    if (!isModalOpen("export-modal")) return; // closed meanwhile: don't scan the folder
    void updatePreview();
  }, PREVIEW_DEBOUNCE_MS);
}

function showProgress(show: boolean): void {
  progressBar.classList.toggle("hidden", !show);
  progressText.style.display = show ? "block" : "none";
  progressFill.style.width = "0%";
  progressText.textContent = "";
}

function showResult(kind: string, html: string): void {
  result.style.display = "block";
  result.className = kind;
  result.innerHTML = html;
}

byId("export-btn").onclick = async () => {
  if (!exporting) result.style.display = "none";
  refreshRangeOptions();
  openModal("export-modal");
  await updatePreview();
};
byId("export-range-group").addEventListener("change", schedulePreview);
byId("export-options").addEventListener("input", schedulePreview);
byId("export-browse-btn").onclick = async () => {
  const picked = await window.api.exportDataset.pickOutput();
  if (picked) byId<HTMLInputElement>("export-path").value = picked;
};

runButton.onclick = async () => {
  if (exporting) return;
  const outputPath = byId<HTMLInputElement>("export-path").value.trim();
  if (!outputPath) {
    toast("Choose an output folder", "error");
    return;
  }
  let options: ReturnType<typeof exportOptions>;
  try {
    options = exportOptions();
  } catch (e) {
    toast(errorMessage(e) || "Invalid export options", "error");
    return;
  }
  const valRatio = valPercent() / 100;
  const upTo = exportUpToName();
  exporting = true;
  previewRequest++;
  syncControls();
  runButton.disabled = true;
  rlog.info(
    "EXPORT",
    `Export started: output=${outputPath} valRatio=${valRatio} testRatio=${options.test_ratio} format=${options.image_format}`,
  );
  showProgress(true);
  try {
    const data = await whileSubscribed(
      window.api.exportDataset.onProgress(({ done, total, phase }) => {
        if (total > 0) progressFill.style.width = percent(done, total);
        progressText.textContent = ((phase && PHASE_TEXT[phase]) || PHASE_TEXT.copying)(
          done,
          total,
        );
      }),
      () => window.api.exportDataset.run(outputPath, valRatio, upTo, options),
    );
    showResult(
      "success",
      `${icon("check")} Exported <strong>${formatNumber(data.total)}</strong> images to <strong>${escapeHtml(data.output_path)}</strong><br>Train: ${formatNumber(data.train_count)} · Val: ${formatNumber(data.val_count)} · Test: ${formatNumber(data.test_count ?? 0)}`,
    );
    toast("Dataset exported!", "success");
    rlog.info(
      "EXPORT",
      `Export complete: ${data.total} images, train=${data.train_count} val=${data.val_count} test=${data.test_count ?? 0}`,
    );
  } catch (e) {
    rlog.error("EXPORT", `Export failed: ${errorText(e)}`);
    showResult("error", `${icon("alert")} ${escapeHtml(errorMessage(e) || "Export failed")}`);
  } finally {
    exporting = false;
    showProgress(false);
    await updatePreview();
  }
};
