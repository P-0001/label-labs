import { expect, test } from "bun:test";
import fs from "node:fs";

const cssPath = new URL("../src/style.css", import.meta.url);
const htmlPath = new URL("../src/index.html", import.meta.url);
const css = fs.readFileSync(cssPath, "utf8");
const html = fs.readFileSync(htmlPath, "utf8");
const lineNumber = (text, offset) => text.slice(0, offset).split("\n").length;

function declarations(text, property) {
  const pattern = new RegExp(`^\\s*${property}\\s*:\\s*(.*?)\\s*;`, "gm");
  return [...text.matchAll(pattern)].map((match) => ({
    value: match[1],
    line: lineNumber(text, match.index),
  }));
}

function checkViolations() {
  const failures = [];
  const add = (name, violations) => {
    if (violations.length)
      failures.push(`${name} (${violations.length}):\n${violations.join("\n")}`);
  };

  const fontViolations = [];
  for (const item of declarations(css, "font-size")) {
    if (!/^var\(--text-(xs|sm|base|md|lg|xl)\)$|^inherit$/.test(item.value)) {
      fontViolations.push(`line ${item.line}: ${item.value}`);
    }
  }
  add("font-size scale", fontViolations);

  const spacingViolations = [];
  for (const property of ["padding(?:-[a-z]+)?", "margin(?:-[a-z]+)?", "gap"]) {
    for (const item of declarations(css, property)) {
      if (
        !/^(?:var\(--space-[1-8]\)|0|auto)(?:\s+(?:var\(--space-[1-8]\)|0|auto))*$/.test(item.value)
      ) {
        spacingViolations.push(`line ${item.line}: ${property} ${item.value}`);
      }
    }
  }
  add("spacing scale", spacingViolations);

  const radiusViolations = declarations(css, "border-radius")
    .filter(
      (item) =>
        !/^(?:var\(--radius-(?:sm|md|full)\)|0)(?:\s+(?:var\(--radius-(?:sm|md|full)\)|0))*$/.test(
          item.value,
        ),
    )
    .map((item) => `line ${item.line}: ${item.value}`);
  add("border-radius scale", radiusViolations);

  const shadowViolations = declarations(css, "box-shadow")
    .filter(
      (item) => !/^(?:var\(--shadow-(?:sm|md|lg|inset)\)|none|0 0 0 9999px[^;]*)$/.test(item.value),
    )
    .map((item) => `line ${item.line}: ${item.value}`);
  add("box-shadow scale", shadowViolations);

  add(
    "suppressed focus",
    [...css.matchAll(/outline\s*:\s*(?:none|0)\b/gi)].map(
      (m) => `line ${lineNumber(css, m.index)}: ${m[0]}`,
    ),
  );

  const reducedMotionMatch = /@media\s*\(prefers-reduced-motion:\s*reduce\)/.exec(css);
  const reducedMotionEnd = reducedMotionMatch
    ? css.indexOf("}", css.indexOf("}", reducedMotionMatch.index) + 1) + 1
    : -1;
  const important = [...css.matchAll(/!important/g)].filter(
    (m) => m.index < (reducedMotionMatch?.index ?? -1) || m.index > reducedMotionEnd,
  );
  add(
    "!important outside reduced-motion",
    important.map((m) => `line ${lineNumber(css, m.index)}: ${m[0]}`),
  );

  add(
    "external/offline URLs",
    [...html.matchAll(/https:\/\/|(?:https?:\/\/[^\s;'"<>]+)/g)]
      .filter((m) => !m[0].startsWith("http://127.0.0.1:") && m[0] !== "http://wails.localhost")
      .map((m) => `line ${lineNumber(html, m.index)}: ${m[0]}`),
  );

  // Absence-based checks pass destroyed CSS, so structural integrity needs separate assertions.
  add(
    "empty declarations",
    [...css.matchAll(/^\s*([a-z-]+)\s*:\s*;/gm)].map(
      (m) => `line ${lineNumber(css, m.index)}: ${m[1]}`,
    ),
  );

  const rootMatch = /:root\s*\{([\s\S]*?)\}/.exec(css);
  const root = rootMatch?.[1] ?? "";
  const rootOffset = rootMatch ? rootMatch.index + rootMatch[0].indexOf(root) : 0;
  const definedTokens = new Set([...root.matchAll(/^\s*(--[\w-]+)\s*:/gm)].map((m) => m[1]));
  const variableViolations = [];
  for (const match of css.matchAll(/var\(\s*([^,\s)]+)/g)) {
    if (!match[1].startsWith("--"))
      variableViolations.push(`line ${lineNumber(css, match.index)}: ${match[0]}`);
  }
  for (const match of css.matchAll(/var\(\s*(--[\w-]+)/g)) {
    if (!definedTokens.has(match[1]))
      variableViolations.push(`line ${lineNumber(css, match.index)}: ${match[1]} is undefined`);
  }
  add("well-formed var()", variableViolations);

  add(
    "concrete :root values",
    [...root.matchAll(/^.*var\([^\n]*$/gm)].map(
      (m) => `line ${lineNumber(css, rootOffset + m.index)}: ${m[0].trim()}`,
    ),
  );

  const modalViolations = [];
  for (const id of [
    "auto-label-modal",
    "export-modal",
    "confirm-modal",
    "shortcuts-modal",
    "settings-modal",
  ]) {
    // confirm-cancel resolves the confirmDialog promise, so it cannot use the generic data-close handler.
    const pattern =
      id === "confirm-modal"
        ? /<button\b[^>]*id\s*=\s*"confirm-cancel"[^>]*>/g
        : new RegExp(`<button\\b[^>]*data-close\\s*=\\s*"${id}"[^>]*>`, "g");
    const controls = [...html.matchAll(pattern)].filter(
      (m) => !/\bhidden\b|display\s*:\s*none/i.test(m[0]),
    );
    if (controls.length !== 1) modalViolations.push(`${id}: found ${controls.length}`);
  }
  add("modal dismiss controls", modalViolations);
  return failures;
}

test("design tokens are enforced", () => {
  const failures = checkViolations();
  expect(failures).toEqual([]);
});
