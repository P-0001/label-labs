// Frameless-window controls. The strip itself is draggable via CSS
// (--wails-draggable); these buttons only forward to the host window.
import { byId } from "./core/ui.js";

const win = window.api.app.window;

// Platform marker for CSS (macOS hides the custom controls: native traffic lights).
// Guess from the user agent first so macOS never paints the custom controls, then
// let the host's answer win.
if (/Macintosh|Mac OS X/.test(navigator.userAgent)) {
  document.documentElement.dataset.platform = "darwin";
}
window.api.app
  .platform()
  .then(({ platform }) => {
    document.documentElement.dataset.platform = platform;
  })
  .catch(() => {});
const maxButton = byId("win-max");

async function syncMaximised() {
  const maximised = await win.isMaximised().catch(() => false);
  const label = maximised ? "Restore" : "Maximize";
  maxButton.title = label;
  maxButton.setAttribute("aria-label", label);
  maxButton.querySelector("use")?.setAttribute("href", maximised ? "#icon-restore" : "#icon-plus");
}

// Failures are already logged by the api.js wrapper; nothing to show the user.
const ignore = () => {};
byId("win-min").addEventListener("click", () => win.minimise().catch(ignore));
byId("win-close").addEventListener("click", () => win.close().catch(ignore));
maxButton.addEventListener("click", async () => {
  await win.toggleMaximise().catch(ignore);
  syncMaximised();
});
// Maximise also happens via double-click on the strip, Win+Up and snapping.
window.addEventListener("resize", syncMaximised);
syncMaximised();
