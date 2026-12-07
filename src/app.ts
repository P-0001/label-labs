// Label Labs renderer entry point. index.html loads api.js first, which defines
// window.api (the only path to the backend); this module then pulls in every
// feature module so each can wire its own controls.
import { rlog, errorMessage } from "./core/log.js";
import { byId } from "./core/ui.js";
import "./core/overlays.js";
import { resizeCanvas } from "./canvas/view.js";
import "./canvas/input.js";
import "./classes/panel.js";
import "./images/list.js";
import "./folder/open.js";
import "./folder/actions.js";
import { restoreLastSession } from "./folder/session.js";
import "./ai/autolabel.js";
import "./export/panel.js";
import { refreshStatsDisplay } from "./settings/panel.js";
import { showTutorialStep } from "./tutorial/overlay.js";
import "./shortcuts.js";
import "./host.js";
import "./titlebar.js";

export { clampLabel, translateLabel } from "./canvas/geometry.js";
export { updateRecentModels } from "./ai/autolabel.js";
export { thumbnailCacheSize } from "./images/list.js";

async function init() {
  rlog.info("RENDERER", "Renderer init started");
  try {
    const version = await window.api.app.version();
    byId("st-version").textContent = `v${version}`;
    rlog.info("RENDERER", `App version: v${version}`);
  } catch (e) {
    rlog.error("RENDERER", `Failed to get app version: ${errorMessage(e) ?? String(e)}`);
  }
  resizeCanvas();
  restoreLastSession();
  refreshStatsDisplay();
  // First-time users get the intro tour once; the flag lives in stats.json.
  try {
    const stats = await window.api.stats.get();
    if (!stats.tutorial_done) showTutorialStep(0);
  } catch {
    // No tour rather than a broken start.
  }
  rlog.info("RENDERER", "Renderer init complete");
}

init();
