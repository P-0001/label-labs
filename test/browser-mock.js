import fs from "node:fs";
import { JSDOM } from "jsdom";

const html = fs.readFileSync(new URL("../src/index.html", import.meta.url), "utf-8");
const dom = new JSDOM(html, { url: "http://localhost/", pretendToBeVisual: true });
dom.window.Element.prototype.scrollIntoView = () => {};

globalThis.window = dom.window;
globalThis.document = dom.window.document;

globalThis.window.api = {
  app: {
    version: async () => "1.1.0",
    platform: async () => ({ platform: "linux", arch: "amd64" }),
    window: {
      minimise: async () => {},
      toggleMaximise: async () => {},
      isMaximised: async () => false,
      close: async () => {},
    },
  },
  stats: {
    get: async () => ({ viewed: 0, labeled: 0, labels_made: 0, exported: 0, auto_labeled: 0 }),
    increment: async () => {},
  },
  log: {
    info: () => {},
    warn: () => {},
    error: () => {},
    debug: () => {},
  },
};

globalThis.ResizeObserver = class ResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
};

globalThis.IntersectionObserver = class IntersectionObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
};

// Mock canvas getContext
const originalGetElementById = document.getElementById.bind(document);
document.getElementById = (id) => {
  const el = originalGetElementById(id);
  if (el && el.tagName === "CANVAS") {
    el.getContext = () => ({
      clearRect: () => {},
      fillRect: () => {},
      drawImage: () => {},
      beginPath: () => {},
      rect: () => {},
      roundRect: () => {},
      fill: () => {},
      stroke: () => {},
      setLineDash: () => {},
      moveTo: () => {},
      lineTo: () => {},
      save: () => {},
      restore: () => {},
      arc: () => {},
      fillText: () => {},
      measureText: () => ({ width: 0 }),
    });
  }
  return el;
};

// Mock DOMRect
globalThis.DOMRect = class DOMRect {
  constructor(x = 0, y = 0, width = 0, height = 0) {
    this.x = x;
    this.y = y;
    this.width = width;
    this.height = height;
    this.top = y;
    this.right = x + width;
    this.bottom = y + height;
    this.left = x;
  }
};
