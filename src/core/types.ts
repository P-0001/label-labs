// Renderer domain types shared across modules. Types only: nothing here may
// emit runtime code, so every consumer must `import type` from this file.
import type {
  Class as BoundClass,
  Image as BoundImage,
} from "../bindings/labellabs-backend/internal/folder/models.js";
import type { Label as BoundLabel } from "../bindings/labellabs-backend/internal/label/models.js";

// Pixel coordinates, either in the image (labels, poseBox, posePoints) or on
// the canvas (mousePos, drawStart, precisionPointer); the field name says which.
export interface Point {
  x: number;
  y: number;
}

// v follows the YOLO pose visibility flag (0 absent, 1 hidden, 2 visible).
export interface Keypoint extends Point {
  v: number;
}

// confidence and ai_generated are set only on labels from auto-label.
interface LabelBase {
  class_id: number;
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  confidence?: number | null;
  ai_generated?: boolean | null;
}

export interface BboxLabel extends LabelBase {
  type: "bbox";
  keypoints?: undefined;
}

export interface PoseLabel extends LabelBase {
  type: "pose";
  keypoints: Keypoint[];
}

// Pixel-coordinate label as held in state.labels and exchanged with the Go service.
export type Label = BboxLabel | PoseLabel;

export type LabelType = Label["type"];

// A project class; its id is its index in state.classes.
export type ProjectClass = BoundClass;

// One row of the folder listing (name, path, has_txt, label_count, class_ids).
export type ImageEntry = BoundImage;

export type Tool = "bbox" | "pose" | "pan";

export type ImageFilter = "all" | "labeled" | "background" | "unlabeled";

// state.history holds JSON.stringify(state.labels) snapshots.
export type HistoryEntry = string;

// A pose box being drawn: start is placed first, end once the box is finished.
export interface PoseBox {
  start: Point;
  end: Point | null;
}

// Resolves true once the image's labels are on the canvas, false if the load
// failed or was superseded.
export type LoadCompletion = (ok: boolean) => void;

export type SaveTimer = ReturnType<typeof setTimeout>;

// Resolves false when the save failed.
export type SavePromise = Promise<boolean>;

// Where a model class lands: a project class id, or "skip" to drop it.
export type AiClassTarget = number | "skip";

// Keyed by the model's numeric class id.
export type AiClassMap = Record<number, AiClassTarget>;

// Result shapes of the Go service calls that its bindings type as untyped maps.

export interface OkResult {
  ok: boolean;
}

// This native operation reports failure in its result instead of rejecting.
export type OpenDataFolderResult = { ok: true } | { ok: false; error: string };

export interface LabelsSaveResult extends OkResult {
  lines: number;
}

export interface TierInstallResult extends OkResult {
  tier: string;
}

export interface TierSelectionResult extends OkResult {
  active_tier: string;
}

export interface AiTier {
  id: string;
  available: boolean;
  installed: boolean;
  active: boolean;
  size_mb: number;
  reason?: string;
  detail?: string;
}

export interface GpuAdapter {
  name: string;
  vendor: string;
  vendor_id?: number;
  vram_mb?: number;
  software: boolean;
  dx12: boolean;
}

export interface GpuReport {
  gpus?: GpuAdapter[];
  tiers?: AiTier[];
  source?: string;
}

export interface ModelLoadResult {
  ok: boolean;
  model_path: string;
  format: string;
  class_names: string[];
  device: string;
  device_name: string;
}

export interface BatchPredictItem {
  image_name: string;
  image_width: number;
  image_height: number;
  labels: Label[];
}

export interface BatchPredictResult {
  items?: BatchPredictItem[];
  total?: number;
  processed?: number;
  errors?: number;
  cancelled?: boolean;
}

export interface ThumbsResult {
  thumbs?: Record<string, string>;
}

export interface AutostartStatus {
  supported: boolean;
  enabled: boolean;
}

export interface AutostartSetResult {
  ok?: boolean;
  enabled?: boolean;
}

export interface Resources {
  cpuWorkers: number;
  memoryLimitMB: number;
  gpuDevice: number;
}

export interface SettingsSnapshot {
  resources: Resources;
  logicalCpus: number;
  defaultWorkers: number;
}

export interface ClearLabelsResult {
  ok: boolean;
  deleted: number;
}

// Labels as the renderer consumes them: the bindings type label.type as string
// and allow null entries, which the Go service never returns.
export interface LabelsResult {
  labels: Label[];
}

export interface PredictResult extends LabelsResult {
  class_names: string[];
}

export interface ExportPreviewResult {
  total: number;
  folder_total: number;
  labeled: number;
  background: number;
  train: number;
  val: number;
  test?: number;
  excluded: number;
  keypoints: number;
  warning?: string;
}

export interface ExportRunResult {
  output_path: string;
  train_count: number;
  val_count: number;
  test_count?: number;
  total: number;
  labeled: number;
  background: number;
}

// Payloads of the backend events exposed as window.api.*.on* subscriptions.

export interface TaskProgress {
  done: number;
  total: number;
  // Go sends null when there is no current item.
  current?: string | null;
}

export interface BatchProgressEvent extends TaskProgress {
  ipps?: number;
}

export interface ExportProgressEvent extends TaskProgress {
  phase?: string;
}

export interface InstallEvent {
  type: string;
  stage?: string;
  pct?: number;
  bytes?: number;
  total?: number;
  line?: string;
}

export interface ContextMenuAction {
  menu: string;
  action: string;
  data?: string;
}

// One image's labels in a labels.saveBatch request (the Go api.BatchLabelItem).
// Journal-recovered labels arrive as the bound type, possibly with null holes.
export interface BatchLabelSave {
  image_name: string;
  image_width: number;
  image_height: number;
  labels: (Label | BoundLabel | null)[];
}
