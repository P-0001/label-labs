import { byId, formatNumber, toast, megabytes, openModal } from "../core/ui.js";
import type {
  AiTier,
  GpuAdapter,
  GpuReport,
  InstallEvent,
  SettingsSnapshot,
} from "../core/types.js";
import { clearLoadedModel } from "../ai/autolabel.js";
import { errorMessage, errorText, rlog } from "../core/log.js";

const TIER_NAMES: Record<string, string> = {
  cpu: "CPU",
  directml: "DirectML",
  winml: "Windows ML",
};
const STAT_FIELDS: Record<string, string> = {
  "stat-viewed": "viewed",
  "stat-labeled": "labeled",
  "stat-labels": "labels_made",
  "stat-exported": "exported",
  "stat-auto": "auto_labeled",
};

// Best tier this machine can run: an installed Windows ML accelerator beats
// DirectML beats CPU.
function recommendedTier(tiers: AiTier[]) {
  if (tiers.some((t) => t.id === "winml" && t.available && t.installed)) return "winml";
  if (tiers.some((t) => t.id === "directml" && t.available)) return "directml";
  return "cpu";
}

function gpuSummary(gpus: GpuAdapter[]) {
  const names = gpus.filter((g) => !g.software).map((g) => g.name);
  return names.length ? names.join(", ") : "None detected";
}

function tierName(id: string) {
  return TIER_NAMES[id] || id.toUpperCase();
}

export async function refreshStatsDisplay() {
  try {
    const stats = await window.api.stats.get();
    for (const [id, key] of Object.entries(STAT_FIELDS))
      byId(id).textContent = formatNumber(stats[key] ?? 0);
  } catch {
    // Stats are informational; keep whatever is shown.
  }
}

export async function openSettings() {
  openModal("settings-modal");
  try {
    byId("settings-version").textContent = await window.api.app.version();
  } catch {
    // Leave the placeholder.
  }
  try {
    const { platform, arch } = await window.api.app.platform();
    byId("settings-platform").textContent = `${platform} (${arch})`;
  } catch {
    // Leave the placeholder.
  }
  await refreshAutostart();
  await renderAiTiers({ reuse: true });
  await renderResources();
  await refreshStatsDisplay();
}

// "Launch at login" row: hidden when the host cannot do it or the call fails.
async function refreshAutostart() {
  const section = byId("settings-startup-section");
  try {
    const { supported, enabled } = await window.api.app.autostart.status();
    byId<HTMLInputElement>("settings-autostart").checked = !!enabled;
    section.hidden = !supported;
  } catch {
    section.hidden = true;
  }
}

byId("settings-autostart").onchange = async () => {
  const box = byId<HTMLInputElement>("settings-autostart");
  const wanted = box.checked;
  box.disabled = true;
  try {
    const result = await window.api.app.autostart.set(wanted);
    if (!result?.ok) throw new Error("not applied");
    box.checked = !!result.enabled;
  } catch {
    box.checked = !wanted;
    toast("Could not change launch at login", "error");
  } finally {
    box.disabled = false;
  }
};

const MIN_MEMORY_MB = 512;
const MAX_MEMORY_MB = 1048576;
const MAX_GPU_DEVICE = 15;

function setResourcesStatus(text: string, isError = false) {
  const status = byId("settings-resources-status");
  status.textContent = text;
  status.classList.toggle("error", isError);
  byId("settings-resources").dataset.state = isError ? "error" : text ? "success" : "idle";
}

function fillResources({ resources, logicalCpus, defaultWorkers }: SettingsSnapshot) {
  resourceLimits = { logicalCpus, defaultWorkers };
  const workers = byId<HTMLInputElement>("settings-cpu-workers");
  workers.max = String(logicalCpus);
  workers.value = String(resources.cpuWorkers);
  byId<HTMLInputElement>("settings-memory-limit").value = String(resources.memoryLimitMB);
  byId<HTMLInputElement>("settings-gpu-device").value = String(resources.gpuDevice);
  byId("settings-cpu-max").textContent = `${logicalCpus} workers`;
  updateResourceControls();
}

// Resource limits: loaded from the backend, validated here for fast feedback
// and again by the backend, whose error message is shown as-is.
let resourceLimits = { logicalCpus: 0, defaultWorkers: 0 };

function paintResourceSlider(slider: HTMLInputElement, text: string) {
  const progress =
    ((Number(slider.value) - Number(slider.min)) / (Number(slider.max) - Number(slider.min))) * 100;
  slider.style.setProperty("--resource-fill", `${progress}%`);
  slider.setAttribute("aria-valuetext", text);
}

function updateResourceControls() {
  const workers = byId<HTMLInputElement>("settings-cpu-workers");
  const cpuText =
    Number(workers.value) === 0
      ? `Auto · ${resourceLimits.defaultWorkers} workers`
      : `${workers.value} / ${resourceLimits.logicalCpus}`;
  byId("settings-cpu-value").textContent = cpuText;
  paintResourceSlider(workers, cpuText);
  const gpu = byId<HTMLInputElement>("settings-gpu-device");
  const gpuText = `Device ${gpu.value}`;
  byId("settings-gpu-value").textContent = gpuText;
  paintResourceSlider(gpu, gpuText);
  const memory = Number(byId<HTMLInputElement>("settings-memory-limit").value.trim());
  const slider = byId<HTMLInputElement>("settings-memory-slider");
  if (!Number.isFinite(memory) || memory < 0 || memory > MAX_MEMORY_MB) return;
  // A logarithmic track gives everyday RAM limits room while retaining the full
  // backend range. The exact field preserves saved values without quantization.
  slider.value = String(
    memory > 0 ? 1 + (Math.log2(Math.max(MIN_MEMORY_MB, memory) / MIN_MEMORY_MB) / 11) * 999 : 0,
  );
  paintResourceSlider(slider, memory === 0 ? "No limit" : `${memory} MB`);
}

function resourcesEdited() {
  byId("settings-memory-limit").removeAttribute("aria-invalid");
  setResourcesStatus("");
  updateResourceControls();
}

for (const id of ["settings-cpu-workers", "settings-gpu-device", "settings-memory-limit"])
  byId(id).oninput = resourcesEdited;

byId("settings-memory-slider").oninput = () => {
  const position = Number(byId<HTMLInputElement>("settings-memory-slider").value);
  byId<HTMLInputElement>("settings-memory-limit").value = String(
    position === 0 ? 0 : Math.round(MIN_MEMORY_MB * 2 ** (((position - 1) / 999) * 11)),
  );
  resourcesEdited();
};

function setResourcesBusy(busy: boolean) {
  byId<HTMLFieldSetElement>("settings-resources-controls").disabled = busy;
  byId<HTMLButtonElement>("settings-resources-apply").disabled = busy;
  byId("settings-resources").setAttribute("aria-busy", String(busy));
}

export async function renderResources() {
  setResourcesBusy(true);
  byId("settings-resources").dataset.state = "loading";
  try {
    const snapshot = await window.api.settings.get();
    fillResources(snapshot);
    byId("settings-memory-limit").removeAttribute("aria-invalid");
    setResourcesBusy(false);
    setResourcesStatus("");
  } catch (e) {
    byId("settings-resources").setAttribute("aria-busy", "false");
    setResourcesStatus(errorMessage(e) || "Resource settings unavailable", true);
  }
}

function readResources() {
  const cpuWorkers = Number(byId<HTMLInputElement>("settings-cpu-workers").value);
  const memoryText = byId<HTMLInputElement>("settings-memory-limit").value.trim();
  const memoryLimitMB = memoryText === "" ? 0 : Number(memoryText);
  const gpuDevice = Number(byId<HTMLInputElement>("settings-gpu-device").value.trim() || "0");
  if (!Number.isInteger(cpuWorkers) || cpuWorkers < 0 || cpuWorkers > resourceLimits.logicalCpus)
    throw new Error(`CPU workers must be Auto or 1 to ${resourceLimits.logicalCpus}`);
  if (
    !Number.isInteger(memoryLimitMB) ||
    (memoryLimitMB !== 0 && (memoryLimitMB < MIN_MEMORY_MB || memoryLimitMB > MAX_MEMORY_MB))
  ) {
    byId("settings-memory-limit").setAttribute("aria-invalid", "true");
    throw new Error(`Memory limit must be 0 (no limit) or ${MIN_MEMORY_MB} to ${MAX_MEMORY_MB} MB`);
  }
  if (!Number.isInteger(gpuDevice) || gpuDevice < 0 || gpuDevice > MAX_GPU_DEVICE)
    throw new Error(`GPU device must be 0 to ${MAX_GPU_DEVICE}`);
  return { cpuWorkers, memoryLimitMB, gpuDevice };
}

byId("settings-resources-apply").onclick = async () => {
  const apply = byId<HTMLButtonElement>("settings-resources-apply");
  let resources;
  try {
    resources = readResources();
  } catch (e) {
    setResourcesStatus(errorMessage(e) || "Invalid resource settings", true);
    return;
  }
  setResourcesBusy(true);
  byId("settings-resources").dataset.state = "loading";
  apply.textContent = "Saving…";
  try {
    const snapshot = await window.api.settings.setResources(resources);
    fillResources(snapshot);
    setResourcesStatus("Saved");
  } catch (e) {
    setResourcesStatus(errorMessage(e) || "Could not save resource settings", true);
  } finally {
    setResourcesBusy(false);
    apply.textContent = "Apply";
  }
};

// One row per tier from /ai/gpu-check, with Set up / Use / Stop using. Tiers the
// machine cannot run are shown greyed out with the reason, never hidden.

// Last gpuCheck report. Opening Settings reuses it; any tier change refetches.
let gpuReport: GpuReport | null = null;

export async function renderAiTiers({ reuse = false } = {}) {
  const list = byId("settings-ai-tiers");
  try {
    const [report, status] = await Promise.all([
      reuse && gpuReport ? gpuReport : window.api.ai.gpuCheck(),
      window.api.ai.status(),
    ]);
    gpuReport = report;
    const device = byId("settings-ai-device");
    device.textContent = (status.device || "cpu").toUpperCase();
    if (status.fallback_reason) device.textContent += ` (fallback: ${status.fallback_reason})`;
    const tiers = report.tiers || [];
    byId("settings-gpu").textContent = gpuSummary(report.gpus || []);
    const recommended = recommendedTier(tiers);
    list.replaceChildren(...tiers.map((tier) => tierRow(tier, tier.id === recommended)));
    renderConverter(!!status.converter_installed);
  } catch (e) {
    list.textContent = errorMessage(e) || "AI status unavailable";
  }
}

function element<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  className: string,
  text?: string | null,
) {
  const el = document.createElement(tag);
  el.className = className;
  if (text != null) el.textContent = text;
  return el;
}

function tierRow(tier: AiTier, recommended: boolean) {
  const name = tierName(tier.id);
  const winml = tier.id === "winml";
  const row = element(
    "div",
    `tier-row${tier.active ? " active" : ""}${tier.available ? "" : " unavailable"}`,
  );
  const title = element("div", "tier-name", name);
  if (tier.detail) title.append(element("span", "tier-badge", tier.detail));
  if (tier.active) title.append(element("span", "tier-badge", "Active"));
  if (recommended) title.append(element("span", "tier-badge", "Recommended"));
  let note = tier.reason || "Unavailable";
  if (tier.available) {
    if (tier.size_mb) note = `${tier.size_mb} MB on disk`;
    else if (winml) note = tier.installed ? "Ready" : "Needs one-time setup";
    else note = tier.id === "directml" ? "Built in" : "Embedded";
  }
  const main = element("div", "tier-main");
  main.append(title, element("div", "tier-note", note));

  const actions = element("div", "tier-actions");
  const action = element(
    "button",
    "tb-btn glass sm",
    tier.active ? "Active" : tier.installed ? "Use" : "Set up",
  );
  action.disabled = tier.active || !tier.available;
  action.onclick = async () => {
    action.disabled = true;
    try {
      if (tier.installed) {
        await window.api.ai.selectTier(tier.id);
        clearLoadedModel();
      } else {
        await withInstallProgress(
          `Setting up ${name}…`,
          (event) => event.stage !== "converter",
          tierProgressText,
          () => window.api.ai.installTier(tier.id),
          true,
        );
        toast(`${name} ready — click Use to activate`, "success");
      }
      await renderAiTiers();
    } catch (e) {
      toast(errorMessage(e) || "AI tier operation failed", "error");
      action.disabled = false;
    }
  };
  actions.append(action);

  // Windows ML cannot be uninstalled from here; stopping just deselects it.
  if (winml && tier.active) {
    const remove = element("button", "tb-btn glass sm danger", "Stop using");
    remove.onclick = async () => {
      try {
        await window.api.ai.uninstallTier(tier.id);
        await renderAiTiers();
      } catch (e) {
        toast(errorMessage(e) || "Could not stop using AI tier", "error");
      } finally {
        if (tier.active) clearLoadedModel();
      }
    };
    actions.append(remove);
  }
  row.append(main, actions);
  return row;
}

function tierProgressText(event: InstallEvent) {
  const stage = event.stage ? event.stage.replaceAll("_", " ") : null;
  if (event.bytes != null && event.total != null) {
    return `${stage || "downloading"} — ${megabytes(event.bytes)}/${megabytes(event.total)} MB`;
  }
  return stage;
}

function converterProgressText(event: InstallEvent) {
  if (event.bytes == null || event.total == null) return null;
  return `Downloading model converter — ${megabytes(event.bytes)}/${megabytes(event.total)} MB`;
}

// Show the shared download bar while install() runs, fed by the install events
// that `accepts` selects. Tiers and the converter report on the same channel.
async function withInstallProgress<T>(
  title: string,
  accepts: (event: InstallEvent) => boolean,
  describe: (event: InstallEvent) => string | null | undefined,
  install: () => Promise<T>,
  indeterminate = false,
) {
  const progress = byId("settings-ai-progress");
  const fill = byId("settings-ai-fill");
  const text = byId("settings-ai-progress-text");
  progress.style.display = "block";
  fill.style.width = indeterminate ? "100%" : "0%";
  // No byte progress for this install: pulse the bar instead of filling it.
  const pulse = indeterminate
    ? fill.animate([{ opacity: 0.25 }, { opacity: 1 }], {
        duration: 900,
        iterations: Infinity,
        direction: "alternate",
      })
    : null;
  text.textContent = title;
  byId("settings-ai-cancel-btn").onclick = () => window.api.ai.installCancel();
  const unsubscribe = window.api.ai.onInstallEvent((event) => {
    if (!accepts(event)) return;
    if (!indeterminate && (event.type === "progress" || event.type === "done"))
      fill.style.width = `${event.pct}%`;
    const line = describe(event);
    if (line) text.textContent = line;
  });
  try {
    return await install();
  } finally {
    unsubscribe();
    pulse?.cancel();
    progress.style.display = "none";
  }
}

// The PyTorch converter is only needed for .pt models.
function renderConverter(installed: boolean) {
  byId("settings-converter-status").textContent = installed ? "Installed" : "Not installed";
  const button = byId<HTMLButtonElement>("settings-converter-btn");
  button.textContent = installed ? "Uninstall" : "Install";
  button.disabled = false;
  button.onclick = async () => {
    button.disabled = true;
    try {
      if (installed) {
        await window.api.ai.uninstallConverter();
      } else {
        await withInstallProgress(
          "Downloading model converter…",
          (event) => event.stage === "converter",
          converterProgressText,
          () => window.api.ai.installConverter(),
        );
      }
      await renderAiTiers();
    } catch (e) {
      toast(errorMessage(e) || "PyTorch converter operation failed", "error");
      button.disabled = false;
    }
  };
}

// Update check: only runs when the user clicks. A failure (for example no
// internet) shows a message and never blocks anything else in the app.
function updateLinkButton(label: string, url: string) {
  const button = element("button", "tb-btn glass sm", label);
  button.type = "button";
  button.onclick = async () => {
    try {
      const result = await window.api.app.openReleaseUrl(url);
      if (!result?.ok) toast("Could not open the download page", "error");
    } catch (e) {
      rlog.warn("UPDATE", `Open release URL failed: ${errorText(e)}`);
      toast(errorMessage(e) || "Could not open the download page", "error");
    }
  };
  return button;
}

function renderUpdateResult(
  result: Awaited<ReturnType<typeof window.api.app.checkForUpdate>>,
  area: HTMLElement,
) {
  area.classList.remove("error");
  if (!result.updateAvailable) {
    area.textContent = `Label Labs ${result.currentVersion} is up to date.`;
    return;
  }
  const title = element(
    "div",
    "settings-update-title",
    `Version ${result.latestVersion} is available (you have ${result.currentVersion}).`,
  );
  const children: HTMLElement[] = [title];
  if (result.notes.trim()) {
    // Release notes are untrusted text: textContent only, never markup.
    children.push(element("pre", "settings-update-notes", result.notes));
  }
  if (result.assetName) children.push(element("div", "tier-note", result.assetName));
  const actions = element("div", "settings-update-actions");
  actions.append(updateLinkButton("Download", result.downloadUrl || result.releaseUrl));
  if (result.releaseUrl) actions.append(updateLinkButton("View release", result.releaseUrl));
  children.push(actions);
  area.replaceChildren(...children);
}

byId("settings-update-btn").onclick = async () => {
  const button = byId<HTMLButtonElement>("settings-update-btn");
  const area = byId("settings-update-result");
  button.disabled = true;
  area.hidden = false;
  area.classList.remove("error");
  area.textContent = "Checking for updates...";
  try {
    renderUpdateResult(await window.api.app.checkForUpdate(), area);
    button.textContent = "Check again";
  } catch (e) {
    rlog.warn("UPDATE", `Update check failed: ${errorText(e)}`);
    area.classList.add("error");
    area.textContent =
      "Could not check for updates. Check your internet connection and try again. Label Labs keeps working offline.";
    button.textContent = "Retry";
  } finally {
    button.disabled = false;
  }
};

byId("settings-btn").onclick = openSettings;
byId("settings-open-data-btn").onclick = async () => {
  try {
    const result = await window.api.app.openDataFolder();
    if (!result?.ok) toast("Could not open data folder", "error");
  } catch (e) {
    toast(errorMessage(e) || "Could not open data folder", "error");
  }
};
