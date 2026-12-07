/* global Bun */
// Pieces shared by the production (minify.js) and dev (dev-frontend.js) renderer
// builds: paths, entry resolution, the Bun bundler config, and the assets copy.
// Cross-platform; run with bun.
import { cp, mkdir } from "node:fs/promises";
import { existsSync } from "node:fs";
import { join, relative } from "node:path";

// Bundled separately: index.html loads api.js (defines window.api) then app.js.
// Each entry may be authored as .js or .ts (the migration is incremental).
export const JS_ENTRIES = ["api.js", "app.js"];
export const CSS_FILE = "style.css";
export const HTML_FILE = "index.html";
export const ASSETS_DIR = "assets";

export const root = join(import.meta.dir, "..");
export const src = join(root, "src");

// "app.js" -> src/app.js, or src/app.ts once that entry has been converted.
export function resolveEntry(entry) {
  const base = entry.replace(/\.js$/, "");
  for (const ext of [".ts", ".js"]) {
    const file = join(src, base + ext);
    if (existsSync(file)) return file;
  }
  throw new Error(`Entry src/${entry} not found (looked for .ts and .js)`);
}

// Bundles one entry. /wails/runtime.js is served by Wails itself, so it stays an
// import. Extra Bun.build options (outdir, sourcemap, ...) come from the caller.
export async function bundleEntry(entry, options = {}) {
  const result = await Bun.build({
    entrypoints: [resolveEntry(entry)],
    target: "browser",
    format: "esm",
    external: ["/wails/*"],
    throw: false,
    ...options,
  });
  if (!result.success) throw new AggregateError(result.logs, `Bundling src/${entry} failed`);
  return result;
}

export async function copyAssets(out) {
  await mkdir(out, { recursive: true });
  if (existsSync(join(src, ASSETS_DIR)))
    await cp(join(src, ASSETS_DIR), join(out, ASSETS_DIR), { recursive: true });
}

// Formats a build failure for the console. Bun.build failures are an AggregateError
// of build logs with file positions; anything else prints its stack.
export function describe(error) {
  if (!(error instanceof AggregateError)) return String(error?.stack ?? error);
  const lines = [error.message];
  for (const log of error.errors) {
    const pos = log.position;
    const where = pos ? `${relative(root, pos.file)}:${pos.line}:${pos.column}: ` : "";
    lines.push(`  ${where}${log.message}`);
  }
  return lines.join("\n");
}
