/* global Bun */
// Builds the production renderer into build/minified/src: one bundled, minified
// app.js plus minified style.css and index.html. Cross-platform; run with bun.
import { mkdir, rm, writeFile } from "node:fs/promises";
import { join, relative } from "node:path";
import { minify as terser } from "terser";
import postcss from "postcss";
import cssnano from "cssnano";
import { minify as minifyHtml } from "html-minifier-terser";
import {
  CSS_FILE,
  HTML_FILE,
  JS_ENTRIES,
  bundleEntry,
  copyAssets,
  describe,
  root,
  src,
} from "./frontend-build.js";

const out = join(root, "build", "minified", "src");

// Resolves to "label ms" so the steps can be reported together once they finish.
const timed = (label, fn) => {
  const start = performance.now();
  return fn().then(() => `${label} ${Math.round(performance.now() - start)}ms`);
};

async function buildJs(entry) {
  // Bun bundles; terser minifies, since its output is smaller than Bun's minifier.
  const result = await bundleEntry(entry);
  const { code } = await terser(await result.outputs[0].text(), {
    module: true,
    compress: { passes: 2 },
    mangle: true,
    format: { ascii_only: true },
  });
  await writeFile(join(out, entry), code);
}

async function buildCss() {
  const file = join(src, CSS_FILE);
  // map: false — postcss otherwise inlines a source map larger than the CSS itself.
  const { css } = await postcss([cssnano()]).process(await Bun.file(file).text(), {
    from: file,
    map: false,
  });
  await writeFile(join(out, CSS_FILE), css);
}

async function buildHtml() {
  const html = await minifyHtml(await Bun.file(join(src, HTML_FILE)).text(), {
    collapseWhitespace: true,
    removeComments: true,
    removeRedundantAttributes: true,
    removeStyleLinkTypeAttributes: true,
    minifyCSS: true,
    minifyJS: true,
    collapseBooleanAttributes: true,
  });
  await writeFile(join(out, HTML_FILE), html);
}

try {
  const start = performance.now();
  await rm(out, { recursive: true, force: true });
  await mkdir(out, { recursive: true });
  await copyAssets(out);
  const steps = await Promise.all([
    ...JS_ENTRIES.map((entry) => timed(entry, () => buildJs(entry))),
    timed("css", buildCss),
    timed("html", buildHtml),
  ]);
  console.log(
    `Minified in ${Math.round(performance.now() - start)}ms (${steps.join(", ")}): ${relative(root, out)}`,
  );
} catch (error) {
  console.error(describe(error));
  process.exit(1);
}
