// @vitest-environment jsdom
import { webcrypto } from "node:crypto";
import { IDBFactory, IDBObjectStore } from "fake-indexeddb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { OfflineDraftRecord } from "../types";
import { hasDurableDesktopStore, listDurableDraftEnvelopes, saveDurableDraft } from "./durableStore";
import { draftRequest, withBrowserDraftStores, type EncryptedDraftPayload } from "./offlineDraftDatabase";
import { listOfflineDraftEnvelopes, loadOfflineDraft, purgeExpiredOfflineDrafts, saveOfflineDraft, updateOfflineDraftStatus } from "./offlineStore";

vi.mock("./durableStore", () => ({
  hasDurableDesktopStore: vi.fn(),
  listDurableDraftEnvelopes: vi.fn(), loadDurableDraft: vi.fn(), purgeExpiredDurableDrafts: vi.fn(),
  saveDurableDraft: vi.fn(), updateDurableDraftStatus: vi.fn()
}));

const passphrase = "offline-test-only-passphrase";
const storeKey = "edugrade.desktop.offline_drafts";
const readPayload = (taskId: string) => withBrowserDraftStores("readonly", (_envelopes, bodies) =>
  draftRequest<EncryptedDraftPayload | undefined>(bodies.get(taskId)));

function record(): OfflineDraftRecord {
  return {
    taskId: "task", anonymousCode: "anonymous", savedAt: "2026-10-03T00:00:00Z", expiresAt: "2026-10-04T00:00:00Z", syncStatus: "draft",
    packageSnapshot: {
      task: { id: "task", revision: 1, exam_id: "exam", question_id: "question", question_no: "1", answer_segment_id: "segment", submission_id: "submission", anonymous_code: "anonymous", source: "test", status: "pending", priority: 1, created_at: "" },
      ocrText: "中文内容与非 BMP 字符 \u{1F4DD}", aiGrades: [], warnings: [], downloadedAt: ""
    },
    draft: { taskId: "task", score: 0, rubricSelections: { point: 0 }, comments: "\u0000\u00FF中文\u{10437}", studentFeedback: "反馈", privateNote: "私有记录", reason: "复核" }
  };
}

describe("browser offline draft encoding compatibility", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.mocked(hasDurableDesktopStore).mockReturnValue(false);
    vi.stubGlobal("crypto", webcrypto);
    vi.stubGlobal("indexedDB", new IDBFactory());
  });
  afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); });

  it("round-trips Unicode contents through encrypted byte Base64 without plaintext storage", async () => {
    const value = record();
    await saveOfflineDraft(value, passphrase);
    expect(await loadOfflineDraft(value.taskId, passphrase)).toEqual(value);
    expect(window.localStorage.getItem(storeKey)).toBeNull();
    expect(await listOfflineDraftEnvelopes()).toEqual([expect.not.objectContaining({ encrypted: expect.anything() })]);
    const payload = await readPayload(value.taskId);
    expect(payload?.version).toBe(1);
    expect(JSON.stringify(payload)).not.toContain(value.draft.privateNote);
    expect(window.atob(payload!.salt)).toHaveLength(16);
    expect(window.atob(payload!.iv)).toHaveLength(12);
  });

  it("decrypts a version-1 payload produced with the previous UTF-16 byte encoder", async () => {
    const value = record();
    const salt = Uint8Array.from({ length: 16 }, (_, index) => index + 128);
    const iv = Uint8Array.from({ length: 12 }, (_, index) => 255 - index);
    const encoder = new TextEncoder();
    const material = await webcrypto.subtle.importKey("raw", encoder.encode(passphrase), "PBKDF2", false, ["deriveKey"]);
    const key = await webcrypto.subtle.deriveKey({ name: "PBKDF2", salt, iterations: 120000, hash: "SHA-256" }, material, { name: "AES-GCM", length: 256 }, false, ["encrypt"]);
    const data = new Uint8Array(await webcrypto.subtle.encrypt({ name: "AES-GCM", iv }, key, encoder.encode(JSON.stringify(value))));
    // 旧实现只将字节映射为单字符；测试保留旧编码器，验证读取兼容而不是自测新编码器。
    const oldBase64 = (bytes: Uint8Array) => window.btoa(Array.from(bytes, (byte) => String.fromCharCode(byte)).join(""));
    const { packageSnapshot: _package, draft: _draft, ...envelope } = value;
    window.localStorage.setItem(storeKey, JSON.stringify([{ ...envelope, encrypted: { version: 1, salt: oldBase64(salt), iv: oldBase64(iv), data: oldBase64(data) } }]));
    const [list, opened] = await Promise.all([listOfflineDraftEnvelopes(), loadOfflineDraft(value.taskId, passphrase)]);
    expect(opened).toEqual(value);
    expect(list).toEqual([envelope]);
    expect(window.localStorage.getItem(storeKey)).toBeNull();
  });

  it("keeps a malformed legacy record on migration failure and permits retry", async () => {
    const original = JSON.stringify([{ taskId: "task" }, { syncStatus: "draft" }]);
    window.localStorage.setItem(storeKey, original);
    await expect(listOfflineDraftEnvelopes()).rejects.toThrow("缺少任务标识");
    expect(window.localStorage.getItem(storeKey)).toBe(original);
    window.localStorage.setItem(storeKey, "[]");
    await expect(listOfflineDraftEnvelopes()).resolves.toEqual([]);
  });

  it("saves more than the legacy localStorage quota across drafts, and only returns metadata in the list", async () => {
    const value = { ...record(), draft: { ...record().draft, comments: "x".repeat(2_700_000) } };
    const second = { ...value, taskId: "second" };
    await Promise.all([saveOfflineDraft(value, passphrase), saveOfflineDraft(second, passphrase)]);
    const [firstBody, secondBody] = await Promise.all([readPayload(value.taskId), readPayload(second.taskId)]);
    expect((firstBody?.data.length ?? 0) + (secondBody?.data.length ?? 0)).toBeGreaterThan(5 * 1024 * 1024);
    expect((await listOfflineDraftEnvelopes()).map((item) => Object.keys(item))).not.toContainEqual(expect.arrayContaining(["encrypted"]));
    expect((await loadOfflineDraft(second.taskId, passphrase))?.draft.comments).toHaveLength(2_700_000);
    expect(window.localStorage.getItem(storeKey)).toBeNull();
  });

  it("uses only native storage under Tauri even if stale browser data exists", async () => {
    window.localStorage.setItem(storeKey, "malformed-past-browser-data");
    const readLocal = vi.spyOn(Storage.prototype, "getItem");
    const openBrowser = vi.spyOn(indexedDB, "open");
    vi.mocked(hasDurableDesktopStore).mockReturnValue(true);
    vi.mocked(listDurableDraftEnvelopes).mockResolvedValue([]);
    await listOfflineDraftEnvelopes("native-session");
    await saveOfflineDraft(record(), undefined, "native-session");
    expect(listDurableDraftEnvelopes).toHaveBeenCalledWith("native-session");
    expect(saveDurableDraft).toHaveBeenCalledWith(record(), "native-session");
    expect(readLocal).not.toHaveBeenCalled();
    expect(openBrowser).not.toHaveBeenCalled();
  });

  it("still rejects wrong credentials instead of returning corrupt draft text", async () => {
    await saveOfflineDraft(record(), passphrase);
    await expect(loadOfflineDraft("task", "wrong-test-passphrase")).rejects.toThrow();
  });

  it.each(["draft", "syncing", "failed", "conflict"] as const)("retains an expired %s command and its original payload", async (syncStatus) => {
    const value = record();
    value.syncStatus = syncStatus;
    value.submissionCommand = {
      id: "frozen-command", taskId: value.taskId, server: "https://grading.example.edu/", actorId: "teacher", tenantId: "tenant",
      payload: { expected_revision: 1, score: 0, rubric_selections: [], comments: "原评语", private_note: "原备注", student_feedback: "原反馈", reason: "原原因" }
    };
    await saveOfflineDraft(value, passphrase);

    expect(await purgeExpiredOfflineDrafts(new Date("2026-10-11T00:00:00Z"), undefined, passphrase)).toBe(0);
    expect(await loadOfflineDraft(value.taskId, passphrase)).toEqual(value);
  });

  it("cleans only confirmed expired drafts while retaining every unsynced scoring record", async () => {
    const legacy = record();
    await saveOfflineDraft(legacy, passphrase);
    const failed = { ...record(), taskId: "ordinary-failed", syncStatus: "failed" as const };
    await saveOfflineDraft(failed, passphrase);
    const confirmed = { ...record(), taskId: "confirmed", submissionCommand: {
      id: "confirmed-command", taskId: "confirmed", server: "https://grading.example.edu/", actorId: "teacher", tenantId: "tenant",
      payload: { expected_revision: 1, score: 0, rubric_selections: [], comments: "", private_note: "", student_feedback: "", reason: "" }
    } };
    await saveOfflineDraft(confirmed, passphrase);
    // 正文保留发送前的状态，外层元数据已经持久化服务端成功确认。
    await updateOfflineDraftStatus("confirmed", { syncStatus: "synced" });
    await saveOfflineDraft({ ...record(), taskId: "future", expiresAt: "2026-10-12T00:00:00Z" }, passphrase);

    expect(await purgeExpiredOfflineDrafts(new Date("2026-10-11T00:00:00Z"), undefined, passphrase)).toBe(1);
    expect((await listOfflineDraftEnvelopes()).map((item) => item.taskId)).toEqual(["future", "ordinary-failed", legacy.taskId]);
  });

  it("does not partially clean when an expired payload cannot be decrypted", async () => {
    await saveOfflineDraft({ ...record(), syncStatus: "synced", savedAt: "2026-10-03T01:00:00Z" }, passphrase);
    await saveOfflineDraft({ ...record(), taskId: "corrupt", syncStatus: "synced" }, passphrase);
    const body = await readPayload("corrupt");
    await withBrowserDraftStores("readwrite", (_envelopes, bodies) => draftRequest(bodies.put({ ...body, data: "corrupt" }, "corrupt")));
    const stored = await listOfflineDraftEnvelopes();

    await expect(purgeExpiredOfflineDrafts(new Date("2026-10-11T00:00:00Z"), undefined, passphrase)).rejects.toThrow();
    expect(await listOfflineDraftEnvelopes()).toEqual(stored);
    expect(await readPayload("task")).toBeDefined();
  });

  it("preserves expired records when the browser key is missing or incorrect", async () => {
    await saveOfflineDraft(record(), passphrase);
    const stored = await listOfflineDraftEnvelopes();

    await expect(purgeExpiredOfflineDrafts(new Date("2026-10-11T00:00:00Z"))).rejects.toThrow("至少 8 位");
    await expect(purgeExpiredOfflineDrafts(new Date("2026-10-11T00:00:00Z"), undefined, "wrong-test-passphrase")).rejects.toThrow();
    expect(await listOfflineDraftEnvelopes()).toEqual(stored);
  });

  it("does not delete a record saved again while cleanup decrypts its old payload", async () => {
    const value = { ...record(), syncStatus: "synced" as const };
    await saveOfflineDraft(value, passphrase);
    const replacement = { ...value, draft: { ...value.draft, comments: "later scoring" } };
    const originalDecrypt = webcrypto.subtle.decrypt.bind(webcrypto.subtle);
    vi.spyOn(webcrypto.subtle, "decrypt").mockImplementationOnce(async (...args) => {
      const decrypted = await originalDecrypt(...args);
      // 元数据故意保持相同，验证清理会复核密文版本。
      await saveOfflineDraft(replacement, passphrase);
      return decrypted;
    });

    expect(await purgeExpiredOfflineDrafts(new Date("2026-10-11T00:00:00Z"), undefined, passphrase)).toBe(0);
    expect(await loadOfflineDraft(value.taskId, passphrase)).toEqual(replacement);
  });

  it("does not silently evict the oldest unconfirmed command after 200 records", async () => {
    const pending = { ...record(), syncStatus: "failed" as const, submissionCommand: {
      id: "oldest-command", taskId: "task", server: "https://grading.example.edu/", actorId: "teacher", tenantId: "tenant",
      payload: { expected_revision: 1, score: 0, rubric_selections: [], comments: "原评语", private_note: "原备注", student_feedback: "原反馈", reason: "原原因" }
    } };
    await saveOfflineDraft(pending, passphrase);
    const oldest = (await listOfflineDraftEnvelopes())[0];
    // 只检查容量处理，其他封装不加载；保留真实加密的最旧命令，无需重复派生 200 次密钥。
    const fillers = Array.from({ length: 199 }, (_, index) => ({ ...oldest, taskId: `filler-${index}` }));
    await withBrowserDraftStores("readwrite", (envelopes) => Promise.all(fillers.map((entry) => draftRequest(envelopes.put(entry)))));
    await saveOfflineDraft({ ...record(), taskId: "newest" }, passphrase);

    expect(await listOfflineDraftEnvelopes()).toHaveLength(201);
    expect(await loadOfflineDraft("task", passphrase)).toEqual(pending);
  });

  it("rolls back the metadata update if writing the encrypted body exceeds quota", async () => {
    await saveOfflineDraft(record(), passphrase);
    const original = IDBObjectStore.prototype.put;
    vi.spyOn(IDBObjectStore.prototype, "put").mockImplementation(function (this: IDBObjectStore, value, key) {
      if (this.name === "encrypted-bodies") throw new DOMException("quota exceeded", "QuotaExceededError");
      return original.call(this, value, key);
    });
    await expect(saveOfflineDraft({ ...record(), syncStatus: "failed" }, passphrase)).rejects.toThrow("quota exceeded");
    expect((await listOfflineDraftEnvelopes())[0].syncStatus).toBe("draft");
    expect(await loadOfflineDraft("task", passphrase)).toEqual(record());
  });
});
