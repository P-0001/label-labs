import type { Label } from "../core/types.js";
import { state } from "../core/state.js";
import { byId, formatNumber, icon, escapeHtml } from "../core/ui.js";
import { getClassColor, getClassName } from "../classes/palette.js";
import { redraw } from "../canvas/draw.js";
import { deleteLabel } from "./store.js";

function labelItemHtml(a: Label): string {
  const keypoints = a.keypoints ? ` · ${formatNumber(a.keypoints.length)} kpts` : "";
  const badge = a.confidence
    ? `<span class="ai-badge">AI ${Math.round(a.confidence * 100)}%</span>`
    : "";
  return `
    <button type="button" class="label-select" aria-pressed="false">
    <span class="label-color-bar" style="background:${escapeHtml(getClassColor(a.class_id))};"></span>
    <span class="label-info">
      <span class="label-class">${escapeHtml(getClassName(a.class_id))}</span>
      <span class="label-meta">${a.type} · class ${a.class_id}${keypoints}</span>
    </span>
    ${badge}
    </button>
    <button type="button" class="label-del" aria-label="Delete label">${icon("trash")}</button>
  `;
}

export function renderLabelList(): void {
  const list = byId("label-list");
  list.innerHTML = "";
  byId("label-count").textContent = `${formatNumber(state.labels.length)} items`;
  byId("st-labels").textContent = `${formatNumber(state.labels.length)} labels`;

  state.labels.forEach((a, i) => {
    const el = document.createElement("div");
    el.className = `label-item${i === state.selectedLabel ? " selected" : ""}`;
    el.innerHTML = labelItemHtml(a);
    // Native right-click menu; the host reports the index back with the action.
    el.style.setProperty("--custom-contextmenu", "label-menu");
    el.style.setProperty("--custom-contextmenu-data", String(i));
    el.querySelector(".label-select")?.setAttribute(
      "aria-pressed",
      String(i === state.selectedLabel),
    );
    el.querySelector(".label-del")?.setAttribute(
      "aria-label",
      `Delete ${getClassName(a.class_id)} label ${i + 1}`,
    );
    el.onclick = (e) => {
      if (e.target instanceof window.Element && e.target.closest(".label-del")) {
        deleteLabel(i);
        return;
      }
      state.selectedLabel = i;
      // Preserve the controls so selection can transition without losing keyboard focus.
      for (const [index, item] of [...list.children].entries()) {
        item.classList.toggle("selected", index === i);
        item.querySelector(".label-select")?.setAttribute("aria-pressed", String(index === i));
      }
      redraw();
    };
    list.appendChild(el);
    if (i === state.selectedLabel) el.scrollIntoView({ block: "nearest" });
  });
}
