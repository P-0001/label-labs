// Builds the dev renderer into build/dev/src, which `wails3 dev` serves instead of
// raw src/ (the browser can't run .ts). Unminified ESM bundles with linked source
// maps; HTML and CSS are copied as-is. Cross-platform; run with bun.
//
//   bun scripts/dev-frontend.js          one-shot build (exits non-zero on error)
//   bun scripts/dev-frontend.js --watch  build, then rebuild when src/ changes
//
// The window does not live-reload: press Ctrl+R after a rebuild.
// `--exit-on-stdin-close` also stops the watcher when stdin ends, for parents that
// pipe it. Off by default: Wails starts background commands with stdin closed.
import { cp, mkdir, rm } from "node:fs/promises";
import { watch } from "node:fs";
import { join, relative } from "node:path";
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

const out = join(root, "build", "dev", "src");
const DEBOUNCE_MS = 150;

const args = new Set(process.argv.slice(2));

// clean wipes the output first; rebuilds overwrite in place so the running window
// never sees a missing directory.
async function build({ clean }) {
  const start = performance.now();
  if (clean) await rm(out, { recursive: true, force: true });
  await mkdir(out, { recursive: true });
  await Promise.all([
    copyAssets(out),
    cp(join(src, CSS_FILE), join(out, CSS_FILE)),
    cp(join(src, HTML_FILE), join(out, HTML_FILE)),
    ...JS_ENTRIES.map((entry) => bundleEntry(entry, { outdir: out, sourcemap: "linked" })),
  ]);
  console.log(`Dev build ${Math.round(performance.now() - start)}ms: ${relative(root, out)}`);
}

async function tryBuild() {
  try {
    await build({ clean: false });
  } catch (error) {
    console.error(describe(error));
    console.error("Build failed; still watching. The previous output is unchanged.");
  }
}

function watchSources() {
  let timer;
  let building = false;
  let pending = false;

  const run = async () => {
    if (building) {
      pending = true;
      return;
    }
    building = true;
    do {
      pending = false;
      await tryBuild();
    } while (pending);
    building = false;
  };

  const watcher = watch(src, { recursive: true }, (_event, filename) => {
    // Editors write swap/backup files next to the source; they never affect a build.
    if (filename && /(^|[\\/])(\.|[^\\/]*~$)|\.(swp|swx|tmp)$/.test(filename)) return;
    clearTimeout(timer);
    timer = setTimeout(run, DEBOUNCE_MS);
  });

  // A watcher error (e.g. src/ removed) must not kill the process silently.
  watcher.on("error", (error) => console.error(`Watcher error: ${error}`));

  const stop = () => {
    clearTimeout(timer);
    watcher.close();
    process.exit(0);
  };
  process.on("SIGINT", stop);
  process.on("SIGTERM", stop);
  if (args.has("--exit-on-stdin-close")) {
    process.stdin.on("end", stop);
    process.stdin.on("close", stop);
    process.stdin.resume();
  }
  console.log(`Watching ${relative(root, src)}/ for changes (reload the window with Ctrl+R)`);
}

if (args.has("--watch")) {
  // A broken tree at startup is not fatal: keep watching so fixing it recovers.
  // No clean: under `wails3 dev` the one-shot build has just populated the output,
  // and wiping it could race the host reading build/dev/src on startup.
  try {
    await build({ clean: false });
  } catch (error) {
    console.error(describe(error));
  }
  watchSources();
} else {
  try {
    await build({ clean: true });
  } catch (error) {
    console.error(describe(error));
    process.exit(1);
  }
}
