// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { bindDurableSession, clearDurableSession, listDurableScanQueue, loadDurableSpoolFile, spoolScanAsset } from "./durableStore";

const mocks = vi.hoisted(() => ({ invoke: vi.fn(), sha256ForFile: vi.fn() }));
vi.mock("@tauri-apps/api/core", () => ({ invoke: mocks.invoke }));
vi.mock("./localRuntime", () => ({ isTauriRuntime: () => true }));
vi.mock("../api/captureUploads", () => ({ sha256ForFile: mocks.sha256ForFile }));

describe("durable session leases", () => {
  beforeEach(async () => {
    mocks.invoke.mockReset();
    mocks.sha256ForFile.mockReset();
    await clearDurableSession();
    mocks.invoke.mockReset();
    let nextSession = 0;
    mocks.invoke.mockImplementation(async (command: string, args?: { sessionId?: string; localAssetId?: string }) => {
      if (command === "bind_durable_session") return `lease-${++nextSession}`;
      if (command === "read_durable_local_asset") {
        if (args?.sessionId === "lease-1" && args.localAssetId === "asset-a") {
          return { filename: "a.pdf", mime: "application/pdf", size: 3, sha256: "hash", chunkSize: 3 };
        }
        throw new Error("asset not found in this account");
      }
      if (command === "read_durable_local_asset_chunk") return new Uint8Array([1, 2, 3]).buffer;
      return undefined;
    });
  });

  it("rejects A's open asset handle after B logs in and cannot resolve A's ID in B", async () => {
    await bindDurableSession("https://example.test", "tenant", "A");
    const sourceA = await loadDurableSpoolFile("asset-a");
    await bindDurableSession("https://example.test", "tenant", "B");
    await expect(sourceA.slice(0, 3)).rejects.toThrow("登录账号已切换");
    expect(mocks.invoke).not.toHaveBeenCalledWith("read_durable_local_asset_chunk", expect.anything());
    await expect(loadDurableSpoolFile("asset-a")).rejects.toThrow("asset not found in this account");
    expect(mocks.invoke).toHaveBeenCalledWith("read_durable_local_asset", { localAssetId: "asset-a", sessionId: "lease-2" });
  });

  it("passes the latest native lease to logout even when renewal did not publish its result", async () => {
    const scope = { server: "https://example.test", tenantId: "tenant", actorId: "A" };
    await bindDurableSession(scope.server, scope.tenantId, scope.actorId);
    const renewing = bindDurableSession(scope.server, scope.tenantId, scope.actorId);
    // 退出先作废界面会话，原生续期完成后仍须用新租约撤销同一账号的离线授权。
    const discardedRenewal = expect(renewing).rejects.toThrow("本地绑定已停止");
    await clearDurableSession(scope);
    await discardedRenewal;
    expect(mocks.invoke).toHaveBeenLastCalledWith("clear_durable_session", { scope, sessionId: "lease-2" });
  });

  it("assembles a negotiated 5 MiB upload part using bounded native reads", async () => {
    const MiB = 1024 * 1024;
    const start = 128;
    const nativeChunk = 4 * MiB;
    const partSize = 5 * MiB;
    mocks.invoke.mockImplementation(async (command: string, args?: { offset: number; length: number }) => {
      if (command === "bind_durable_session") return "lease-1";
      if (command === "read_durable_local_asset") {
        return { filename: "scan.pdf", mime: "application/pdf", size: start + partSize, sha256: "hash", chunkSize: nativeChunk };
      }
      if (command === "read_durable_local_asset_chunk" && args) {
        if (args.length > nativeChunk) throw new Error("native read limit exceeded");
        return new Uint8Array(args.length).fill(args.offset === start ? 1 : 2).buffer;
      }
      return undefined;
    });
    await bindDurableSession("https://example.test", "tenant", "A");
    const source = await loadDurableSpoolFile("scan");
    const part = await source.slice(start, start + partSize);
    expect(part.size).toBe(partSize);
    expect(part.type).toBe("application/pdf");
    const reads = mocks.invoke.mock.calls.filter(([action]) => action === "read_durable_local_asset_chunk");
    expect(reads.map(([, args]) => args)).toEqual([
      { localAssetId: "scan", offset: start, length: nativeChunk, sessionId: "lease-1" },
      { localAssetId: "scan", offset: start + nativeChunk, length: MiB, sessionId: "lease-1" }
    ]);
    const seam = await new Promise<Uint8Array>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(new Uint8Array(reader.result as ArrayBuffer));
      reader.onerror = () => reject(reader.error);
      reader.readAsArrayBuffer(part.slice(nativeChunk - 1, nativeChunk + 1));
    });
    expect(Array.from(seam)).toEqual([1, 2]);
  });

  it("rejects a partial binary response", async () => {
    await bindDurableSession("https://example.test", "tenant", "A");
    const source = await loadDurableSpoolFile("asset-a");
    mocks.invoke.mockResolvedValueOnce(new ArrayBuffer(2));
    await expect(source.slice(0, 3)).rejects.toThrow("本地扫描原件分块不完整");
  });

  it("resumes a spool at the native offset and sends raw bytes with bounded metadata headers", async () => {
    const lease = "912a3e30-f26b-4f50-8090-0641766f7043";
    const asset = "1abf8a09-a130-4ea6-8f3b-2dd2c467660a";
    const bytes = new Uint8Array([4, 5, 0, 128, 255]);
    const file = new File([bytes], "scan.pdf", { type: "application/pdf" });
    vi.spyOn(file, "slice").mockImplementation((start, end) =>
      Object.assign(new Blob(), { arrayBuffer: async () => bytes.slice(start, end).buffer })
    );
    mocks.sha256ForFile.mockResolvedValueOnce("hash");
    mocks.invoke
      .mockResolvedValueOnce(lease)
      .mockResolvedValueOnce({ localAssetId: asset, chunkSize: 2, confirmedOffset: 2 })
      .mockResolvedValueOnce(4)
      .mockResolvedValueOnce(5)
      .mockResolvedValueOnce({ id: asset });

    await bindDurableSession("https://example.test", "tenant", "A");
    await expect(spoolScanAsset({ file })).resolves.toEqual({ id: asset });
    const writes = mocks.invoke.mock.calls.filter(([command]) => command === "write_spool_local_asset_chunk");
    expect(writes).toEqual([
      ["write_spool_local_asset_chunk", new Uint8Array([0, 128]).buffer, {
        headers: { "x-edugrade-session-id": lease, "x-edugrade-local-asset-id": asset, "x-edugrade-chunk-offset": "2" }
      }],
      ["write_spool_local_asset_chunk", new Uint8Array([255]).buffer, {
        headers: { "x-edugrade-session-id": lease, "x-edugrade-local-asset-id": asset, "x-edugrade-chunk-offset": "4" }
      }]
    ]);
    expect(mocks.invoke).toHaveBeenLastCalledWith("complete_spool_local_asset", { localAssetId: asset, sessionId: lease });
  });

  it.each([0, 1])("packs durable writes at both upload boundaries after %i MiB was confirmed", async (confirmedMiB) => {
    const mib = 1024 * 1024;
    const file = new File([], "scan.pdf", { type: "application/pdf" });
    const size = 20 * mib + 37;
    Object.defineProperty(file, "size", { value: size });
    const slice = vi.spyOn(file, "slice").mockImplementation((start = 0, end = 0) =>
      Object.assign(new Blob(), { arrayBuffer: async () => new ArrayBuffer(end - start) })
    );
    mocks.sha256ForFile.mockResolvedValueOnce("hash");
    mocks.invoke.mockImplementation(async (command, body, options) => {
      if (command === "bind_durable_session") return "lease-1";
      if (command === "begin_spool_local_asset") {
        return { localAssetId: "asset-a", confirmedOffset: confirmedMiB * mib, chunkSize: 4 * mib };
      }
      if (command === "write_spool_local_asset_chunk") {
        return Number(options.headers["x-edugrade-chunk-offset"]) + body.byteLength;
      }
      return { id: "asset-a" };
    });

    await bindDurableSession("https://example.test", "tenant", "A");
    await expect(spoolScanAsset({ file })).resolves.toEqual({ id: "asset-a" });
    const boundaries = [confirmedMiB, 4, 5, 8, 10, 12, 15, 16, 20].map(offset => offset * mib);
    boundaries.push(size);
    expect(slice.mock.calls).toEqual(boundaries.slice(1).map((end, index) => [boundaries[index], end]));
  });

  it("does not send an A chunk whose bytes arrive after B logs in", async () => {
    const file = new File(["abc"], "a.pdf");
    let finishRead!: (bytes: ArrayBuffer) => void;
    let startRead!: () => void;
    const reading = new Promise<void>((resolve) => { startRead = resolve; });
    vi.spyOn(file, "slice").mockImplementation(() => Object.assign(new Blob(), {
      arrayBuffer: () => new Promise<ArrayBuffer>((resolve) => { finishRead = resolve; startRead(); })
    }));
    mocks.sha256ForFile.mockResolvedValueOnce("hash");
    await bindDurableSession("https://example.test", "tenant", "A");
    mocks.invoke.mockResolvedValueOnce({ localAssetId: "asset-a", confirmedOffset: 0, chunkSize: 3 });
    const spooling = spoolScanAsset({ file });
    await reading;
    await bindDurableSession("https://example.test", "tenant", "B");
    finishRead(new Uint8Array([97, 98, 99]).buffer);

    await expect(spooling).rejects.toThrow("登录账号已切换");
    expect(mocks.invoke.mock.calls.map(([command]) => command)).not.toContain("write_spool_local_asset_chunk");
  });

  it("does not begin an A spool under B after file hashing finishes late", async () => {
    let finishHash!: (hash: string) => void;
    mocks.sha256ForFile.mockImplementationOnce(() => new Promise((resolve) => { finishHash = resolve; }));
    await bindDurableSession("https://example.test", "tenant", "A");
    const spooling = spoolScanAsset({ file: new File(["abc"], "a.pdf", { type: "application/pdf" }) });
    await bindDurableSession("https://example.test", "tenant", "B");
    finishHash("0123456789abcdef");
    await expect(spooling).rejects.toThrow("登录账号已切换");
    expect(mocks.invoke).not.toHaveBeenCalledWith("begin_spool_local_asset", expect.anything());
  });

  it("keeps A's queue through logout and restart while B and another server stay empty", async () => {
    const scopes = new Map<string, string>();
    let lease = 0;
    mocks.invoke.mockImplementation(async (command: string, args?: { sessionId?: string; server?: string; tenantId?: string; actorId?: string }) => {
      if (command === "bind_durable_session") {
        const next = `lease-${++lease}`;
        scopes.set(next, `${args?.server}|${args?.tenantId}|${args?.actorId}`);
        return next;
      }
      if (command === "list_durable_scan_queue") {
        return scopes.get(args?.sessionId ?? "") === "https://school.test|tenant|A"
          ? [{ id: "A-private-queue", status: "pending" }]
          : [];
      }
      return undefined;
    });
    const oldA = await bindDurableSession("https://school.test", "tenant", "A");
    expect((await listDurableScanQueue(oldA)).map((item) => item.id)).toEqual(["A-private-queue"]);
    await clearDurableSession();
    await expect(listDurableScanQueue(oldA)).rejects.toThrow("登录账号已切换");
    const b = await bindDurableSession("https://school.test", "tenant", "B");
    expect(await listDurableScanQueue(b)).toEqual([]);
    const otherServer = await bindDurableSession("https://other.test", "tenant", "A");
    expect(await listDurableScanQueue(otherServer)).toEqual([]);
    await clearDurableSession(); // 应用重启后没有可用的原生租约。
    const newA = await bindDurableSession("https://school.test", "tenant", "A");
    expect(newA).not.toBe(oldA);
    expect((await listDurableScanQueue(newA)).map((item) => item.id)).toEqual(["A-private-queue"]);
    await expect(listDurableScanQueue(oldA)).rejects.toThrow("登录账号已切换");
  });
});
