import { expect, test } from "bun:test";
import "./browser-mock.js";
import "../src/app.js";
import { state } from "../src/core/state.js";

async function withExportUI(work) {
  const originalAPI = window.api.exportDataset;
  const originalState = { images: state.images, currentIdx: state.currentIdx };
  const controls = [...document.querySelectorAll("#export-modal input, #export-modal select")].map(
    (el) => ({ el, value: el.value, checked: el.checked }),
  );
  state.images = [{ name: "a.png" }, { name: "b.png" }];
  state.currentIdx = 1;
  try {
    await work();
  } finally {
    window.api.exportDataset = originalAPI;
    Object.assign(state, originalState);
    for (const { el, value, checked } of controls) {
      el.value = value;
      el.checked = checked;
    }
    document.getElementById("export-modal").classList.remove("open");
  }
}

// Option edits are debounced by 200 ms; let the window elapse before
// asserting on the folder-reading preview.
const settlePreview = () => new Promise((r) => setTimeout(r, 250));

const samplePreview = {
  total: 10,
  labeled: 8,
  background: 2,
  train: 6,
  val: 2,
  test: 2,
  excluded: 3,
  keypoints: 0,
};

test("export sends image controls and custom splits consistently through preview and run", async () => {
  await withExportUI(async () => {
    const previews = [];
    let runArgs;
    let released = false;
    document.getElementById("split-slider").value = "20";
    document.getElementById("export-test-slider").value = "20";
    document.getElementById("export-image-format").value = "jpeg";
    document.getElementById("export-quality").value = "95";
    document.getElementById("export-max-dimension").value = "1280";
    document.getElementById("export-seed").value = "0";
    document.querySelector('input[name="export-range"][value="upto"]').checked = true;
    document.getElementById("export-path").value = "/dataset";
    window.api.exportDataset = {
      preview: async (...args) => {
        previews.push(args);
        return samplePreview;
      },
      onProgress: () => () => {
        released = true;
      },
      run: async (...args) => {
        runArgs = args;
        expect(document.getElementById("export-seed").disabled).toBe(true);
        expect(document.getElementById("export-run-btn").disabled).toBe(true);
        return { total: 10, train_count: 6, val_count: 2, test_count: 2, output_path: "/dataset" };
      },
    };
    await document.getElementById("export-btn").onclick();
    const options = {
      image_format: "jpeg",
      jpeg_quality: 95,
      max_dimension: 1280,
      test_ratio: 0.2,
      seed: 0,
      exclude_unlabeled: true,
    };
    expect(previews[0]).toEqual([0.2, "b.png", options]);
    expect(document.getElementById("export-preview").textContent).toContain(
      "3 untouched images excluded",
    );
    await document.getElementById("export-run-btn").onclick();
    expect(runArgs).toEqual(["/dataset", 0.2, "b.png", options]);
    expect(released).toBe(true);
    expect(document.getElementById("export-result").textContent).toContain("Test: 2");
    expect(document.getElementById("export-seed").disabled).toBe(false);
    expect(document.getElementById("generate-txt-btn")).toBeNull();
  });
});

test("invalid splits disable export and original files disable transform controls", async () => {
  await withExportUI(async () => {
    let runs = 0;
    window.api.exportDataset = {
      preview: async () => samplePreview,
      run: async () => {
        runs++;
      },
    };
    await document.getElementById("export-btn").onclick();
    document.getElementById("export-image-format").value = "original";
    document
      .getElementById("export-image-format")
      .dispatchEvent(new window.Event("input", { bubbles: true }));
    await Promise.resolve();
    expect(document.getElementById("export-quality").disabled).toBe(true);
    expect(document.getElementById("export-max-dimension").disabled).toBe(true);
    document.getElementById("split-slider").value = "90";
    document.getElementById("export-test-slider").value = "20";
    document
      .getElementById("export-test-slider")
      .dispatchEvent(new window.Event("input", { bubbles: true }));
    expect(document.getElementById("export-run-btn").disabled).toBe(true);
    await settlePreview();
    expect(document.getElementById("export-preview").textContent).toContain(
      "leave some images for training",
    );
    document.getElementById("export-path").value = "/dataset";
    await document.getElementById("export-run-btn").onclick();
    expect(runs).toBe(0);
  });
});

test("rapid option changes collapse into one folder read and show only the latest preview", async () => {
  await withExportUI(async () => {
    const pending = [];
    window.api.exportDataset = { preview: async () => samplePreview };
    await document.getElementById("export-btn").onclick();
    window.api.exportDataset.preview = () => new Promise((resolve) => pending.push(resolve));
    const slider = document.getElementById("split-slider");
    slider.value = "20";
    slider.dispatchEvent(new window.Event("input", { bubbles: true }));
    slider.value = "30";
    slider.dispatchEvent(new window.Event("input", { bubbles: true }));
    slider.value = "40";
    slider.dispatchEvent(new window.Event("input", { bubbles: true }));
    await settlePreview();
    expect(pending).toHaveLength(1);
    pending[0]({ ...samplePreview, val: 4 });
    await Promise.resolve();
    await Promise.resolve();
    expect(document.getElementById("export-preview").textContent).toContain("Val: 4");
    slider.value = "50";
    slider.dispatchEvent(new window.Event("input", { bubbles: true }));
    await settlePreview();
    expect(pending).toHaveLength(2);
    // Drain it: an unsettled request leaves previewInFlight set, and the next
    // test's updatePreview awaits it.
    pending[1]({ ...samplePreview, val: 6 });
    await Promise.resolve();
    await Promise.resolve();
  });
});

test("export defaults to original files and one edit triggers one preview", async () => {
  await withExportUI(async () => {
    const format = document.getElementById("export-image-format");
    expect(format.options[0].value).toBe("original");
    expect(format.value).toBe("original");
    let previews = 0;
    window.api.exportDataset = {
      preview: async () => {
        previews++;
        return samplePreview;
      },
    };
    await document.getElementById("export-btn").onclick();
    expect(document.getElementById("export-max-dimension").disabled).toBe(true);
    previews = 0;
    format.value = "png";
    format.dispatchEvent(new window.Event("input", { bubbles: true }));
    format.dispatchEvent(new window.Event("change", { bubbles: true }));
    await settlePreview();
    expect(previews).toBe(1);
  });
});

test("export preview shows a label-shape warning instead of detection labels", async () => {
  await withExportUI(async () => {
    window.api.exportDataset = {
      preview: async () => ({ ...samplePreview, warning: "Polygon <rows> copied." }),
    };
    await document.getElementById("export-btn").onclick();
    const text = document.getElementById("export-preview").textContent;
    expect(text).toContain("Labels copied unchanged");
    expect(text).toContain("Polygon <rows> copied.");
    expect(text).not.toContain("Detection labels");
  });
});
