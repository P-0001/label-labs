import { byId, openModal } from "./ui.js";

const projectToolsBtn = byId("project-tools-btn");
const projectToolsMenu = byId("project-tools-menu");

// Close whatever overlay is on top. Returns false when none was open.
export function closeTopmostOverlay(): boolean {
  const overlays = [
    ...document.querySelectorAll<HTMLElement>(
      ".modal-backdrop.open, #recent-folders-menu.open, #project-tools-menu.open",
    ),
  ];
  const classFilterMenu = byId("img-classfilter-menu");
  if (!classFilterMenu.classList.contains("hidden")) overlays.push(classFilterMenu);
  const overlay = overlays.at(-1);
  if (!overlay) return false;
  if (overlay === classFilterMenu) overlay.classList.add("hidden");
  else overlay.classList.remove("open");
  return true;
}

document.querySelectorAll<HTMLElement>("[data-close]").forEach((button) => {
  button.onclick = () => {
    const target = button.dataset.close;
    if (target) byId(target).classList.remove("open");
  };
});
document.querySelectorAll<HTMLElement>(".modal-backdrop").forEach((modal) => {
  modal.onclick = (e) => {
    if (e.target === modal) modal.classList.remove("open");
  };
});

projectToolsBtn.addEventListener("click", (e) => {
  e.stopPropagation();
  projectToolsMenu.classList.toggle("open");
});
projectToolsMenu.addEventListener("click", () => projectToolsMenu.classList.remove("open"));
// The tutorial opens this menu itself; clicks on its popup must not close it.
document.addEventListener("click", (e) => {
  // Document clicks target elements.
  if (!(e.target as Element).closest("#project-tools, #tutorial-pop"))
    projectToolsMenu.classList.remove("open");
});

byId("st-shortcuts").onclick = () => openModal("shortcuts-modal");
