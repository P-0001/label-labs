import { state, GOLDEN_ANGLE } from "../core/state.js";

// Visually distinct defaults for new classes, in suggestion order.
const CLASS_COLOR_PALETTE = [
  "#C44CD9",
  "#4C9FD9",
  "#3CC98C",
  "#E8A33D",
  "#E0506E",
  "#7A6CF0",
  "#2EC4B6",
  "#F25C54",
  "#8AC926",
  "#FF8FA3",
  "#5B8DEF",
  "#D741A7",
  "#00B4A6",
  "#F4A259",
  "#9B5DE5",
  "#43AA8B",
  "#F9C74F",
  "#577590",
  "#EF476F",
  "#06D6A0",
];

export function getClassColor(classId: number): string {
  return state.classes[classId]?.color || "#888888";
}

export function getClassName(classId: number): string {
  return state.classes[classId]?.name || `class_${classId}`;
}

function hslToHex(h: number, s: number, l: number): string {
  s /= 100;
  l /= 100;
  const k = (n: number) => (n + h / 30) % 12;
  const a = s * Math.min(l, 1 - l);
  const channel = (n: number) => {
    const c = l - a * Math.max(-1, Math.min(k(n) - 3, Math.min(9 - k(n), 1)));
    return Math.round(255 * c)
      .toString(16)
      .padStart(2, "0");
  };
  return `#${channel(0)}${channel(8)}${channel(4)}`;
}

// First palette colour not used by an existing class. Once the palette is
// exhausted, walk the hue wheel by the golden angle for more distinct colours.
export function nextUnusedClassColor(): string {
  const used = new Set(state.classes.map((c) => (c.color || "").toLowerCase()));
  const free = CLASS_COLOR_PALETTE.find((col) => !used.has(col.toLowerCase()));
  return free || hslToHex((state.classes.length * GOLDEN_ANGLE) % 360, 65, 55);
}
