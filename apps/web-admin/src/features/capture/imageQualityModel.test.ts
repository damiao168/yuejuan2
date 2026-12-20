import { describe, expect, it } from "vitest";
import type { ImageQualityRun } from "../../api/capture";
import { buildQualityDimensionRows } from "./imageQualityModel";

describe("image quality workspace model", () => {
  it("reads all seven explainable dimensions in the product order", () => {
    const run = {
      quality_report: {
        dimensions: {
          completeness: { score: 99.5, status: "passed" },
          effective_resolution: { score: 75, status: "review" },
          sharpness: { score: 92, status: "passed" },
          geometry: { score: 88, status: "passed" },
          illumination_contrast: { score: 80, status: "passed" },
          occlusion_reflection: { score: 97, status: "passed" },
          noise_compression: { score: 90, status: "passed" },
        },
      },
    } as unknown as ImageQualityRun;

    const rows = buildQualityDimensionRows(run);
    expect(rows).toHaveLength(7);
    expect(rows.map((row) => row.key)).toEqual([
      "completeness",
      "effective_resolution",
      "sharpness",
      "geometry",
      "illumination_contrast",
      "occlusion_reflection",
      "noise_compression",
    ]);
    expect(rows[1]).toMatchObject({ label: "有效分辨率", score: 75, status: "review" });
  });
});
