import { afterEach, describe, expect, it, vi } from "vitest";
import { apiClient } from "./client";
import {
  createReferenceCrop, getReferenceMaterials, getReferenceSources, getRunReferenceMaterials, getTaskReferenceMaterials,
  recoverReferenceCommand, resumeReferenceCommand, saveReferenceMaterials, withdrawReferenceMaterials,
  type ReferenceCropInput, type ReferenceSaveInput, type ReferenceWithdrawInput
} from "./referenceMaterials";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function jsonResponse(value: unknown, status = 200) {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

describe("参考材料读取 HTTP 边界", () => {
  it("编码考试与题目标识，并将来源页与材料清单原样交给编辑器", async () => {
    const sources = { sources: [{ page_ref: "page/1" }] };
    const materials = { materials: { mode: "legacy_unrecorded", items: [] } };
    const request = vi.spyOn(apiClient, "request").mockResolvedValueOnce(sources).mockResolvedValueOnce(materials);

    await expect(getReferenceSources("exam/1")).resolves.toBe(sources);
    await expect(getReferenceMaterials("exam/1", "题目/2")).resolves.toBe(materials);
    expect(request.mock.calls).toEqual([
      ["/api/v1/exams/exam%2F1/reference-material-sources", { method: "GET", signal: undefined }],
      ["/api/v1/exams/exam%2F1/questions/%E9%A2%98%E7%9B%AE%2F2/reference-materials", { method: "GET", signal: undefined }]
    ]);
  });

  it("按阅卷任务或试改运行读取冻结材料，并保留服务端的来源投影", async () => {
    const taskMaterials = { materials: { frozen: true, items: [{ source: { name: "", page_ref: "" } }] } };
    const runMaterials = { materials: { frozen: true, items: [{ source: { name: "原卷", page_ref: "page/1" } }] } };
    const request = vi.spyOn(apiClient, "request").mockResolvedValueOnce(taskMaterials).mockResolvedValueOnce(runMaterials);

    // 阅卷任务响应清空来源标识，运行查询的授权投影不同。
    await expect(getTaskReferenceMaterials("task/1")).resolves.toBe(taskMaterials);
    await expect(getRunReferenceMaterials("run/1", "question/2")).resolves.toBe(runMaterials);
    expect(request.mock.calls).toEqual([
      ["/api/v1/review-tasks/task%2F1/reference-materials", { method: "GET", signal: undefined }],
      ["/api/v1/scoring-runs/run%2F1/questions/question%2F2/reference-materials", { method: "GET", signal: undefined }]
    ]);
  });
});

describe("参考材料命令 HTTP 边界", () => {
  it("reads the receipt under the encoded exam and command IDs", async () => {
    const receipt = { command: { command_id: "command/id", status: "succeeded", operation: "reference.crop", result: { crop_ref: "crop/1", role: "" } } };
    const request = vi.spyOn(apiClient, "request").mockResolvedValue(receipt);
    // 裁图回执可先于角色选择返回，读取时保留该结果供编辑器复核。
    await expect(recoverReferenceCommand("exam/id", "command/id")).resolves.toBe(receipt);
    expect(request).toHaveBeenCalledWith("/api/v1/exams/exam%2Fid/reference-material-commands/command%2Fid", { method: "GET", signal: undefined });
  });

  it("resumes only the command ID under the exact exam and question path", async () => {
    const receipt = { command: { command_id: "command/id", status: "rejected" } };
    const response = new Response(JSON.stringify(receipt), { headers: { "Content-Type": "application/json" } });
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(response);
    vi.stubGlobal("fetch", fetchMock);

    await expect(resumeReferenceCommand("exam/id", "question/id", "command/id")).resolves.toEqual(receipt);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [path, init] = fetchMock.mock.calls[0];
    expect(path).toBe("/api/v1/exams/exam%2Fid/questions/question%2Fid/reference-material-commands/command%2Fid/resume");
    expect(init).toMatchObject({ method: "POST", credentials: "include" });
    expect(init?.body).toBeUndefined();
    const headers = new Headers(init?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toBeTruthy();
  });
  it("并发写入各自的材料命令键，并保留原始正文、资源范围和响应", async () => {
    const crop: ReferenceCropInput = {
      command_id: "crop-command", page_ref: "page/1", page_sha256: "hash", page_width: 1200, page_height: 1000,
      pixel_bbox: { x: 10, y: 20, width: 300, height: 200 }
    };
    const save: ReferenceSaveInput = {
      command_id: "save-command", expected_revision: 3, mode: "reference_images",
      items: [{ crop_ref: "crop/1", role: "question_diagram", ordinal: 1 }]
    };
    const withdraw: ReferenceWithdrawInput = {
      command_id: "withdraw-command", expected_authorization_revision: 2, reason: "授权已撤销"
    };
    const cropped = { crop: { crop_ref: "crop/1", role: "" } };
    const saved = { materials: { revision: 4, items: save.items } };
    const withdrawn = { materials: { authorization_revision: 3, use_state: "withdrawn", frozen: true } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(jsonResponse(cropped, 201))
      .mockResolvedValueOnce(jsonResponse(saved))
      .mockResolvedValueOnce(jsonResponse(withdrawn));
    vi.stubGlobal("fetch", fetchMock);

    await expect(Promise.all([
      createReferenceCrop("exam/1", "question/2", crop),
      saveReferenceMaterials("exam/1", "question/2", save),
      withdrawReferenceMaterials("exam/1", "question/2", "manifest/3", withdraw)
    ])).resolves.toEqual([cropped, saved, withdrawn]);
    const path = "/api/v1/exams/exam%2F1/questions/question%2F2";
    expect(fetchMock.mock.calls.map(([url, init]) => {
      const headers = new Headers(init?.headers);
      return [url, init?.method, init?.credentials, headers.get("X-EduGrade-CSRF"), headers.get("Idempotency-Key"), init?.body];
    })).toEqual([
      [`${path}/reference-material-crops`, "POST", "include", "1", crop.command_id, JSON.stringify(crop)],
      [`${path}/reference-materials`, "PUT", "include", "1", save.command_id, JSON.stringify(save)],
      [`${path}/reference-materials/manifest%2F3/withdraw`, "POST", "include", "1", withdraw.command_id, JSON.stringify(withdraw)]
    ]);
  });

  it("将修订冲突和权限拒绝交给编辑器处理", async () => {
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(jsonResponse({ error: { code: "reference_material_revision_conflict" } }, 409))
      .mockResolvedValueOnce(jsonResponse({ error: { code: "forbidden" } }, 403));
    vi.stubGlobal("fetch", fetchMock);

    await expect(saveReferenceMaterials("exam", "question", {
      command_id: "stale-save", expected_revision: 1, mode: "text_only", items: []
    })).rejects.toMatchObject({ name: "ApiClientError", status: 409, code: "reference_material_revision_conflict" });
    await expect(withdrawReferenceMaterials("exam", "question", "manifest", {
      command_id: "forbidden-withdraw", expected_authorization_revision: 1, reason: "授权已撤销"
    })).rejects.toMatchObject({ name: "ApiClientError", status: 403, code: "forbidden" });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });
});
