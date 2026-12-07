import { expect, test } from "bun:test";
import "./browser-mock.js";

test("tutorial opens its panels and follows measured targets through navigation and layout changes", async () => {
  window.innerWidth = 1280;
  window.innerHeight = 800;
  let completed = 0;
  let resized;
  globalThis.ResizeObserver = class {
    constructor(callback) {
      resized = callback;
    }
    observe() {}
    disconnect() {}
  };
  window.api.app.platform = async () => ({ platform: "win32", arch: "x64" });
  window.api.ai = { gpuCheck: async () => ({ tiers: [] }), status: async () => ({}) };
  window.api.stats.increment = async () => {
    completed++;
  };
  document.querySelector("#settings-modal .modal-body").getBoundingClientRect = () =>
    new DOMRect(400, 80, 480, 660);

  const steps = [
    ["Open Folder", "#open-folder-btn", [100, 12, 120, 36]],
    ["Project tools", "#project-tools-menu", [650, 60, 296, 320]],
    ["Tools", "#tool-toolbar", [240, 60, 280, 40]],
    ["Classes", "#right-panel .panel-section", [960, 60, 300, 140]],
    ["Auto Label", "#auto-label-btn", [658, 90, 280, 50]],
    ["Export", "#export-btn", [658, 240, 280, 50]],
    ["Help & Shortcuts", "#shortcuts-modal .modal-box", [414, 50, 452, 700]],
    ["Settings", "#settings-modal .settings-section", [434, 100, 412, 120]],
    ["PyTorch converter", "#settings-converter-btn", [770, 430, 76, 35]],
  ];
  let popupHeight = 250;
  for (const [, selector, rect] of steps) {
    const target = document.querySelector(selector);
    target.getBoundingClientRect = () =>
      target.closest(".pt-menu:not(.open), .modal-backdrop:not(.open)") ||
      target.parentElement.closest("details:not([open])")
        ? new DOMRect()
        : new DOMRect(...rect);
  }
  const pop = document.getElementById("tutorial-pop");
  pop.getBoundingClientRect = () =>
    new DOMRect(parseFloat(pop.style.left) || 0, parseFloat(pop.style.top) || 0, 320, popupHeight);
  const next = document.getElementById("tutorial-next-btn");
  const back = document.getElementById("tutorial-back-btn");
  const spot = document.getElementById("tutorial-spot");
  const tick = () => new Promise((resolve) => window.requestAnimationFrame(resolve));
  const check = (index) => {
    const [title, selector] = steps[index];
    expect(document.getElementById("tutorial-title").textContent).toBe(title);
    const target = document.querySelector(selector);
    const bounds = target.getBoundingClientRect();
    const viewport = target.closest(".modal-body")?.getBoundingClientRect();
    expect(bounds.width > 0 && bounds.height > 0).toBeTruthy();
    expect(spot.classList.contains("hidden")).toBe(false);
    expect(parseFloat(spot.style.left)).toBe(Math.max(0, viewport?.left ?? 0, bounds.left - 8));
    expect(parseFloat(spot.style.top)).toBe(Math.max(0, viewport?.top ?? 0, bounds.top - 8));
    expect(parseFloat(spot.style.width)).toBe(
      Math.min(window.innerWidth, viewport?.right ?? window.innerWidth, bounds.right + 8) -
        Math.max(0, viewport?.left ?? 0, bounds.left - 8),
    );
    const popup = pop.getBoundingClientRect();
    expect(popup.left >= 16 && popup.right <= window.innerWidth - 16).toBeTruthy();
    expect(popup.top >= 16 && popup.bottom <= window.innerHeight - 16).toBeTruthy();
    for (const panel of document.querySelectorAll(
      "#project-tools-menu, #settings-modal, #shortcuts-modal",
    )) {
      expect(panel.classList.contains("open")).toBe(panel.contains(target));
    }
  };

  await import("../src/app.js");
  await tick();
  check(0);
  expect(back.disabled).toBe(true);
  for (let index = 1; index < steps.length; index++) {
    next.click();
    await tick();
    check(index);
  }
  expect(document.getElementById("settings-platform").textContent).toBe("win32 (x64)");
  expect(document.getElementById("settings-converter-status").textContent).toBe("Not installed");

  popupHeight = 330;
  steps.at(-1)[2][1] = 600;
  resized();
  await tick();
  check(steps.length - 1);
  steps.at(-1)[2][1] = 300;
  document.querySelector("#settings-modal .modal-body").dispatchEvent(new window.Event("scroll"));
  await tick();
  check(steps.length - 1);
  window.innerWidth = 900;
  window.innerHeight = 600;
  window.dispatchEvent(new window.Event("resize"));
  await tick();
  check(steps.length - 1);
  window.innerWidth = 1280;
  window.innerHeight = 800;
  steps.at(-1)[2][1] = 65;
  document.querySelector("#settings-modal .modal-body").dispatchEvent(new window.Event("scroll"));
  await tick();
  check(steps.length - 1);
  expect(parseFloat(spot.style.height)).toBe(28);
  for (let index = steps.length - 2; index >= 0; index--) {
    back.click();
    await tick();
    check(index);
  }
  for (let index = 1; index < steps.length; index++) next.click();
  next.click();
  expect(pop.classList.contains("hidden")).toBe(true);
  expect(
    document.querySelectorAll(
      "#project-tools-menu.open, #settings-modal.open, #shortcuts-modal.open",
    ).length,
  ).toBe(0);
  expect(completed).toBe(1);
  document.getElementById("settings-tutorial-btn").click();
  check(0);
  next.click();
  document.getElementById("tutorial-skip-btn").click();
  expect(document.getElementById("project-tools-menu").classList.contains("open")).toBe(false);
  expect(completed).toBe(2);
  document.getElementById("settings-tutorial-btn").click();
  next.dispatchEvent(
    new window.KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true }),
  );
  expect(document.activeElement.id).toBe("tutorial-skip-btn");
  document.activeElement.dispatchEvent(
    new window.KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
  );
  expect(pop.classList.contains("hidden")).toBe(true);
  expect(document.activeElement.id).toBe("settings-btn");
});
