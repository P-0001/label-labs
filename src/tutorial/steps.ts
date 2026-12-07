export interface TutorialStep {
  /** CSS selector of the element the step highlights. */
  selector: string;
  title: string;
  body: string;
}

export const TUTORIAL_STEPS: readonly TutorialStep[] = [
  {
    selector: "#open-folder-btn",
    title: "Open Folder",
    body: "Pick the folder of images you want to label. Label Labs reads them and writes one .txt file next to each image — the standard YOLO layout.",
  },
  {
    selector: "#project-tools-menu",
    title: "Project tools",
    body: "This menu contains Auto label, Export dataset, and Clear all labels. These actions become available after you open an image folder.",
  },
  {
    selector: "#tool-toolbar",
    title: "Tools",
    body: "Choose BBox, Pose, or Pan from the toolbar. You can also switch tools with B, P, and M.",
  },
  {
    selector: "#right-panel .panel-section",
    title: "Classes",
    body: "Add a class with a name + color. The order is the YOLO class ID (0, 1, 2…). Switch classes fast with number keys 1–9, click the color dot to change it.",
  },
  {
    selector: "#auto-label-btn",
    title: "Auto Label",
    body: "Run a YOLO model (.pt or .onnx) on the current image or all unlabeled ones. Choose CPU, DirectML, or Windows ML acceleration in Settings.",
  },
  {
    selector: "#export-btn",
    title: "Export",
    body: "Export a ready-to-train YOLO dataset with JPEG, PNG, or original images. Customize image size, quality, train/validation/test splits, and the split seed. Labeled and viewed images are included; untouched images are optional.",
  },
  {
    selector: "#shortcuts-modal .modal-box",
    title: "Help & Shortcuts",
    body: "Open this shortcut list from the status-bar Shortcuts chip or press ?. Use it to look up tools, image navigation, saving, and label editing commands.",
  },
  {
    selector: "#settings-modal .settings-section",
    title: "Settings",
    body: "The gear button opens Settings. Replay this tutorial here, choose AI acceleration, review your statistics, or open your data folder.",
  },
  {
    selector: "#settings-converter-btn",
    title: "PyTorch converter",
    body: "Install the converter here to use .pt models, or uninstall it to free disk space. ONNX models work without it. Only open .pt models from sources you trust.",
  },
];
