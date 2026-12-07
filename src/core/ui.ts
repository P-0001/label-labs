import { state, TOAST_DURATION_MS } from "./state.js";

// Looks up an element that index.html always provides, so a miss is a bug and
// throws. T is the caller's claim about the element's type; it is not checked
// at runtime (tests install no DOM constructors to check against).
export function byId<T extends HTMLElement = HTMLElement>(id: string): T {
  const el = optionalById<T>(id);
  if (!el) throw new Error(`Missing element #${id}`);
  return el;
}

// For elements index.html may legitimately omit.
export function optionalById<T extends HTMLElement = HTMLElement>(id: string): T | null {
  // getElementById is typed HTMLElement | null; narrowing to the caller's T is
  // the same unchecked claim as in byId.
  return document.getElementById(id) as T | null;
}

const HTML_ESCAPES: Record<string, string> = {
  "&": "&amp;",
  "<": "&lt;",
  ">": "&gt;",
  '"': "&quot;",
  "'": "&#39;",
};

export function escapeHtml(s: unknown): string {
  return String(s).replace(/[&<>"']/g, (c) => HTML_ESCAPES[c]);
}

// All controls share the local SVG symbols in index.html, keeping icons offline.
export function icon(name: string): string {
  return `<svg class="ui-icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><use href="#icon-${escapeHtml(name)}"></use></svg>`;
}

const numberFormatter = new Intl.NumberFormat();
const megabytesFormatter = new Intl.NumberFormat(undefined, {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

export function formatNumber(value: number): string {
  return numberFormatter.format(value);
}

export function plural(n: number, word: string, pluralWord = `${word}s`): string {
  return `${formatNumber(n)} ${n === 1 ? word : pluralWord}`;
}

export function megabytes(bytes: number): string {
  return megabytesFormatter.format(bytes / 1048576);
}

export function percent(done: number, total: number, digits = 0): string {
  return total > 0 ? `${((done / total) * 100).toFixed(digits)}%` : "0%";
}

export function openModal(id: string): void {
  byId(id).classList.add("open");
}

export function closeModal(id: string): void {
  byId(id).classList.remove("open");
}

export function isModalOpen(id: string): boolean {
  return byId(id).classList.contains("open");
}

// Run `work` with a backend event subscription that is always released.
export async function whileSubscribed<T>(
  unsubscribe: () => void,
  work: () => T | PromiseLike<T>,
): Promise<T> {
  try {
    return await work();
  } finally {
    unsubscribe();
  }
}

export type ToastType = "" | "info" | "success" | "error";

let toastTimer: ReturnType<typeof setTimeout> | undefined;

export function toast(msg: string, type: ToastType = ""): void {
  const el = byId("toast");
  el.textContent = msg;
  el.className = `show ${type}`;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (el.className = ""), TOAST_DURATION_MS);
}

const FOCUSABLE = "button, [href], input, select, textarea, [tabindex]:not([tabindex='-1'])";

export interface ConfirmCheck {
  label: string;
  checked?: boolean;
  required?: boolean;
}

export interface ConfirmOptions {
  title: string;
  message: string;
  ok?: string;
  danger?: boolean;
  check?: ConfirmCheck | null;
}

export interface ConfirmResult {
  ok: boolean;
  checked: boolean;
}

function isDisabled(el: Element): boolean {
  return "disabled" in el && Boolean(el.disabled);
}

// Themed replacement for window.confirm. `check` adds an acknowledgement box;
// with check.required the confirm button stays disabled until it is ticked.
export function confirmDialog({
  title,
  message,
  ok = "Confirm",
  danger = false,
  check = null,
}: ConfirmOptions): Promise<ConfirmResult> {
  const previouslyFocused = document.activeElement;
  const modal = byId("confirm-modal");
  // The modal markup always has its .modal-box.
  const box = modal.querySelector<HTMLElement>(".modal-box") ?? modal;
  const okBtn = byId<HTMLButtonElement>("confirm-ok");
  const ackBox = byId<HTMLInputElement>("confirm-ack");
  byId("confirm-title").textContent = title;
  byId("confirm-message").textContent = message;
  byId("confirm-icon").innerHTML = icon(danger ? "alert" : "help");
  okBtn.textContent = ok;
  box.classList.toggle("danger", !!danger);
  okBtn.classList.toggle("danger", !!danger);
  byId("confirm-ack-row").classList.toggle("show", !!check);
  if (check) {
    byId("confirm-ack-label").textContent = check.label;
    ackBox.checked = !!check.checked;
    okBtn.disabled = !!check.required && !ackBox.checked;
    ackBox.onchange = () => {
      if (check.required) okBtn.disabled = !ackBox.checked;
    };
  } else {
    okBtn.disabled = false;
    ackBox.onchange = null;
  }
  modal.classList.add("open");

  return new Promise((resolve) => {
    const settle = (confirmed: boolean) => {
      modal.classList.remove("open");
      document.removeEventListener("keydown", onKey, true);
      okBtn.disabled = false;
      if (
        previouslyFocused?.isConnected &&
        !isDisabled(previouslyFocused) &&
        "focus" in previouslyFocused &&
        typeof previouslyFocused.focus === "function"
      )
        previouslyFocused.focus();
      resolve({ ok: confirmed, checked: check ? ackBox.checked : false });
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        settle(false);
      } else if (e.key === "Enter" && !okBtn.disabled) {
        e.stopPropagation();
        settle(true);
      } else if (e.key === "Tab") {
        // Keep focus inside the dialog.
        e.preventDefault();
        const focusable = [...box.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
          (el) => !isDisabled(el) && el.offsetParent !== null,
        );
        if (!focusable.length) return;
        const index = focusable.findIndex((el) => el === document.activeElement);
        const step = e.shiftKey ? -1 : 1;
        focusable[(index + step + focusable.length) % focusable.length].focus();
      }
    };
    document.addEventListener("keydown", onKey, true);
    okBtn.onclick = () => settle(true);
    byId("confirm-cancel").onclick = () => settle(false);
    const closeBtn = optionalById("confirm-x");
    if (closeBtn) closeBtn.onclick = () => settle(false);
    modal.onclick = (e) => {
      if (e.target === modal) settle(false);
    };
    okBtn.focus();
  });
}

function errorField(err: unknown, key: string): unknown {
  return err && typeof err === "object" ? Reflect.get(err, key) : undefined;
}

// Backend AI errors carry a stable code somewhere in their message.
const AI_ERROR_MESSAGES: [string, string][] = [
  ["conversion_failed", "Could not convert this .pt model to ONNX."],
  [
    "pt_unsupported_platform",
    "Converting .pt models needs Windows x64, Linux x64 or macOS on Apple Silicon. Export the model to .onnx first.",
  ],
  ["model_not_found", "Model file not found. Choose a valid .pt or .onnx file."],
  ["bad_model_file", "This file looks corrupt or is not a YOLO model (.pt / .onnx)."],
  [
    "model_load_failed",
    "Could not load the model. Make sure it is a YOLO .pt or .onnx model exported with Ultralytics.",
  ],
  ["no_model_loaded", "Load a model first."],
  ["image_not_found", "Image not found on disk."],
  ["out_of_memory", "Out of memory. Try CPU mode instead, or use a smaller model."],
  ["bad_image", "Image could not be decoded — it may be corrupt or too large."],
  ["inference_failed", "Inference failed. Try a different image or restart the app."],
];

// Every destructive or folder-wide action refuses to start while auto-label
// is writing labels, and checks again after any confirmation dialog.
export function busyWithAutoLabel(): boolean {
  if (!state.aiRunning) return false;
  toast("Wait for auto-labeling to finish", "error");
  return true;
}

export function aiErrorMessage(err: unknown): string {
  const message = errorField(err, "message");
  const code = String(message || errorField(err, "code") || "").toLowerCase();
  const match = AI_ERROR_MESSAGES.find(([key]) => code.includes(key));
  return match ? match[1] : String(message || "AI operation failed.");
}
