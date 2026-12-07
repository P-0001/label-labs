import { byId, closeModal } from "../core/ui.js";
import { TUTORIAL_STEPS } from "./steps.js";
import { openSettings } from "../settings/panel.js";

const SPOT_PADDING = 8;
const POP_MARGIN = 16;
const POP_GAP = 14;

const pop = byId("tutorial-pop");
const spot = byId("tutorial-spot");
const nextBtn = byId<HTMLButtonElement>("tutorial-next-btn");

let currentStep = 0;
let frame = 0;
let resizeObserver: ResizeObserver | undefined;

// Panels a step may need open. A step whose target lives inside one opens it
// and closes the others.
function surfaces() {
  return [byId("project-tools-menu"), byId("settings-modal"), byId("shortcuts-modal")];
}

function isOpen() {
  return !pop.classList.contains("hidden");
}

function currentTarget() {
  return document.querySelector(TUTORIAL_STEPS[currentStep].selector);
}

function schedulePosition() {
  if (frame || !isOpen()) return;
  frame = window.requestAnimationFrame(() => {
    frame = 0;
    positionTutorial();
  });
}

// Highlight the target, clipped to its scrolling modal body, and place the
// popup beside it: right, left, below, above, else pinned to the bottom.
function positionTutorial() {
  if (!isOpen()) return;
  const target = currentTarget();
  if (!target) return;
  const bounds = target.getBoundingClientRect();
  if (!bounds.width || !bounds.height) {
    spot.classList.add("hidden");
    return;
  }
  const viewport = target.closest(".modal-body")?.getBoundingClientRect();
  const left = Math.max(0, viewport?.left ?? 0, bounds.left - SPOT_PADDING);
  const top = Math.max(0, viewport?.top ?? 0, bounds.top - SPOT_PADDING);
  const right = Math.min(
    window.innerWidth,
    viewport?.right ?? window.innerWidth,
    bounds.right + SPOT_PADDING,
  );
  const bottom = Math.min(
    window.innerHeight,
    viewport?.bottom ?? window.innerHeight,
    bounds.bottom + SPOT_PADDING,
  );
  spot.style.left = `${left}px`;
  spot.style.top = `${top}px`;
  spot.style.width = `${Math.max(0, right - left)}px`;
  spot.style.height = `${Math.max(0, bottom - top)}px`;
  spot.classList.toggle("hidden", right <= left || bottom <= top);

  const { width, height } = pop.getBoundingClientRect();
  const maxLeft = Math.max(POP_MARGIN, window.innerWidth - width - POP_MARGIN);
  const maxTop = Math.max(POP_MARGIN, window.innerHeight - height - POP_MARGIN);
  const centeredLeft = Math.max(POP_MARGIN, Math.min((left + right - width) / 2, maxLeft));
  const centeredTop = Math.max(POP_MARGIN, Math.min((top + bottom - height) / 2, maxTop));
  const candidates = [
    { left: right + POP_GAP, top: centeredTop },
    { left: left - width - POP_GAP, top: centeredTop },
    { left: centeredLeft, top: bottom + POP_GAP },
    { left: centeredLeft, top: top - height - POP_GAP },
  ];
  const fits = (c: { left: number; top: number }) =>
    c.left >= POP_MARGIN && c.left <= maxLeft && c.top >= POP_MARGIN && c.top <= maxTop;
  const placement = candidates.find(fits) || { left: centeredLeft, top: maxTop };
  pop.style.left = `${placement.left}px`;
  pop.style.top = `${placement.top}px`;
}

// Settings content renders asynchronously, so re-find the step's target once
// it has and bring it into view.
async function openSettingsFor(panel: Element) {
  await openSettings();
  const target = currentTarget();
  if (!isOpen() || !target || !panel.contains(target)) return;
  target.scrollIntoView({ block: "nearest", inline: "nearest", behavior: "instant" });
  schedulePosition();
}

export function showTutorialStep(index: number) {
  resizeObserver ||= new ResizeObserver(schedulePosition);
  const step = TUTORIAL_STEPS[index];
  const target = step && document.querySelector(step.selector);
  if (!target) return endTutorial();
  resizeObserver.disconnect();

  // A spotlight needs visible bounds even when its settings section is collapsed.
  for (
    let details = target.closest("details");
    details;
    details = details.parentElement?.closest("details") ?? null
  ) {
    details.open = true;
  }

  const surface = target.closest(".pt-menu, .modal-backdrop");
  for (const panel of surfaces()) {
    const opening = panel === surface && !panel.classList.contains("open");
    panel.classList.toggle("open", panel === surface);
    if (opening && panel.id === "settings-modal") openSettingsFor(panel);
  }

  currentStep = index;
  byId("tutorial-step-label").textContent = `Step ${index + 1} / ${TUTORIAL_STEPS.length}`;
  byId("tutorial-title").textContent = step.title;
  byId("tutorial-body").textContent = step.body;
  byId<HTMLButtonElement>("tutorial-back-btn").disabled = index === 0;
  nextBtn.textContent = index === TUTORIAL_STEPS.length - 1 ? "Done" : "Next";
  pop.classList.remove("hidden");
  target.scrollIntoView({ block: "nearest", inline: "nearest", behavior: "instant" });
  positionTutorial();
  resizeObserver.observe(target);
  resizeObserver.observe(pop);
  const modal = target.closest(".modal-box");
  if (modal) resizeObserver.observe(modal);
  nextBtn.focus({ preventScroll: true });
}

export function endTutorial() {
  resizeObserver?.disconnect();
  window.cancelAnimationFrame(frame);
  frame = 0;
  for (const panel of surfaces()) panel.classList.remove("open");
  spot.classList.add("hidden");
  pop.classList.add("hidden");
  byId("settings-btn").focus({ preventScroll: true });
  // A file-backed flag (stats.json in userData), not localStorage, so the
  // tour shows once per profile like the rest of the app's persistent state.
  window.api.stats.increment({ tutorial_done: 1 }).catch(() => {});
}

nextBtn.onclick = () =>
  currentStep >= TUTORIAL_STEPS.length - 1 ? endTutorial() : showTutorialStep(currentStep + 1);
byId("tutorial-back-btn").onclick = () => {
  if (currentStep > 0) showTutorialStep(currentStep - 1);
};
byId("tutorial-skip-btn").onclick = endTutorial;
byId("settings-tutorial-btn").onclick = () => {
  closeModal("settings-modal");
  showTutorialStep(0);
};
window.addEventListener("resize", schedulePosition);
document.addEventListener("scroll", schedulePosition, true);
pop.addEventListener("keydown", (event) => {
  if (event.key === "Escape") {
    event.stopPropagation();
    endTutorial();
  }
  if (event.key === "Tab") {
    const buttons = [...pop.querySelectorAll<HTMLButtonElement>("button:not(:disabled)")];
    const index = buttons.findIndex((button) => button === document.activeElement);
    buttons[(index + (event.shiftKey ? buttons.length - 1 : 1)) % buttons.length].focus();
    event.preventDefault();
  }
});
