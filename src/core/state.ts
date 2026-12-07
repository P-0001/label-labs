import type {
  AiClassMap,
  ImageEntry,
  ImageFilter,
  Label,
  LoadCompletion,
  Point,
  PoseBox,
  ProjectClass,
  SavePromise,
  SaveTimer,
  Tool,
  HistoryEntry,
} from "./types.js";

// Shared renderer state. Feature modules read and write it directly; anything
// only one module needs lives in that module instead.
export interface RendererState {
  // Folder and image list
  currentFolder: string | null;
  images: ImageEntry[];
  currentIdx: number;
  imgFilter: ImageFilter;
  classFilter: Set<number>;
  visible: number[]; // indices into images that pass the current filters
  rendered: number; // how many of `visible` have rows in the DOM

  // The loaded image and its labels. loadedIdx is the image that `labels`
  // actually belongs to; during navigation it can lag behind currentIdx.
  loadToken: number;
  loadCompletion: LoadCompletion | null;
  loadedIdx: number;
  imgEl: HTMLImageElement | null;
  imgWidth: number;
  imgHeight: number;
  labels: Label[];
  selectedLabel: number;
  history: HistoryEntry[];
  carryForward: Label[] | null;

  // Persistence
  savedSnapshot: string | null;
  saveTimer: SaveTimer | null;
  savePromise: SavePromise | null;

  // Classes
  classes: ProjectClass[];
  selectedClass: number;

  // Canvas view and tools
  tool: Tool;
  zoom: number;
  pan: Point;
  fitted: boolean;
  mousePos: Point | null; // canvas coordinates
  precisionPointer: Point | null; // canvas coordinates
  spaceDown: boolean;
  drawing: boolean;
  drawStart: Point | null; // canvas coordinates
  poseBox: PoseBox | null; // image coordinates
  posePoints: Point[]; // image coordinates

  // Auto-label
  modelLoaded: boolean;
  aiClassNames: string[];
  aiClassMap: AiClassMap;

  // Long-running jobs that lock out conflicting edits
  reindexing: boolean;
  aiRunning: boolean;
}

export const state: RendererState = {
  // Folder and image list
  currentFolder: null,
  images: [],
  currentIdx: -1,
  imgFilter: "all",
  classFilter: new Set(),
  visible: [], // indices into images that pass the current filters
  rendered: 0, // how many of `visible` have rows in the DOM

  // The loaded image and its labels. loadedIdx is the image that `labels`
  // actually belongs to; during navigation it can lag behind currentIdx.
  loadToken: 0,
  loadCompletion: null,
  loadedIdx: -1,
  imgEl: null,
  imgWidth: 0,
  imgHeight: 0,
  labels: [],
  selectedLabel: -1,
  history: [],
  carryForward: null,

  // Persistence
  savedSnapshot: null,
  saveTimer: null,
  savePromise: null,

  // Classes
  classes: [],
  selectedClass: 0,

  // Canvas view and tools
  tool: "bbox",
  zoom: 1,
  pan: { x: 0, y: 0 },
  fitted: true,
  mousePos: null,
  precisionPointer: null,
  spaceDown: false,
  drawing: false,
  drawStart: null,
  poseBox: null,
  posePoints: [],

  // Auto-label
  modelLoaded: false,
  aiClassNames: [],
  aiClassMap: {},

  // Long-running jobs that lock out conflicting edits
  reindexing: false,
  aiRunning: false,
};

export const MAX_HISTORY = 50;
export const SAVE_DEBOUNCE_MS = 2500;
export const TOAST_DURATION_MS = 2500;
export const SAVED_INDICATOR_MS = 3000;
export const ZOOM_MIN = 0.05;
export const ZOOM_MAX = 20;
export const ZOOM_WHEEL_OUT = 0.9;
export const ZOOM_WHEEL_IN = 1.1;
export const ZOOM_BTN_IN = 1.25;
export const ZOOM_BTN_OUT = 0.8;
export const FIT_MARGIN = 1;
export const PAN_MARGIN_RATIO = 0.15;
export const MIN_DRAW_SIZE = 5;
export const DRAG_THRESHOLD_PX = 3;
export const GOLDEN_ANGLE = 137.508;
export const DEFAULT_CLASS: ProjectClass = { name: "object", color: "#C44CD9" };
// Canvas 2D cannot read CSS custom properties, so keep these in sync by hand
// with --font-mono and --font-sans in src/style.css.
export const LABEL_FONT = "600 10px 'Cascadia Mono', Consolas, monospace";
export const KEYPOINT_FONT = "600 10px 'Segoe UI Variable Text', 'Segoe UI', sans-serif";
export const LABEL_H = 16;
