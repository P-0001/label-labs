import { expect, test } from "bun:test";

import "./browser-mock.js";
import { clampLabel, translateLabel } from "../src/app.js";
import { labelToYoloLine } from "../src/canvas/geometry.js";

test("clamps boxes and pose keypoints to image bounds", () => {
  const result = clampLabel(
    {
      type: "pose",
      x1: -10,
      y1: -5,
      x2: 110,
      y2: 120,
      keypoints: [
        { x: -2, y: 50, v: 2 },
        { x: 50, y: 130, v: 2 },
      ],
    },
    100,
    100,
  );
  expect(result).toStrictEqual({
    type: "pose",
    x1: 0,
    y1: 0,
    x2: 100,
    y2: 100,
    keypoints: [
      { x: 0, y: 50, v: 2 },
      { x: 50, y: 100, v: 2 },
    ],
  });
  expect(clampLabel({ x1: 200, y1: 200, x2: 300, y2: 300 }, 100, 100)).toStrictEqual({
    x1: 100,
    y1: 100,
    x2: 100,
    y2: 100,
  });
});

test("translation stops at the edge and keeps pose geometry aligned", () => {
  const result = translateLabel(
    { type: "pose", x1: 20, y1: 30, x2: 60, y2: 70, keypoints: [{ x: 30, y: 40, v: 2 }] },
    -50,
    80,
    100,
    100,
  );
  expect(result).toStrictEqual({
    type: "pose",
    x1: 0,
    y1: 60,
    x2: 40,
    y2: 100,
    keypoints: [{ x: 10, y: 70, v: 2 }],
  });
});

test("clampLabel handles unloaded and inverted geometry", () => {
  const label = { x1: 80, y1: 70, x2: 20, y2: 10, keypoints: [{ x: 50, y: 40 }] };
  expect(clampLabel(label)).toStrictEqual(label);
  expect(clampLabel(label, 100, 100)).toStrictEqual({
    ...label,
    x1: 20,
    y1: 10,
    x2: 80,
    y2: 70,
  });
});

test("labelToYoloLine matches the Go writer for bbox and pose labels", () => {
  const box = { type: "bbox", class_id: 2, x1: 80, y1: 70, x2: 20, y2: 10 };
  expect(labelToYoloLine(box, 200, 100)).toBe("2 0.250000 0.400000 0.300000 0.600000");
  const pose = {
    type: "pose",
    class_id: 0,
    x1: -10,
    y1: 0,
    x2: 50,
    y2: 120,
    keypoints: [
      { x: 25, y: 30, v: 2 },
      { x: 150, y: -5, v: 1 },
    ],
  };
  expect(labelToYoloLine(pose, 100, 100)).toBe(
    "0 0.250000 0.500000 0.500000 1.000000 0.250000 0.300000 2 1.000000 0.000000 1",
  );
});
