import type { OfflineDraftEnvelope } from "./offlineStore";

const databaseName = "edugrade.desktop.offline-drafts";
const envelopeStore = "envelopes";
const bodyStore = "encrypted-bodies";
const legacyStorageKey = "edugrade.desktop.offline_drafts";

export interface EncryptedDraftPayload {
  version: 1;
  salt: string;
  iv: string;
  data: string;
}

type LegacyEnvelope = OfflineDraftEnvelope & { encrypted?: EncryptedDraftPayload };

function openDatabase(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    if (!globalThis.indexedDB) throw new Error("当前浏览器无法使用 IndexedDB，不能保存离线草稿。");
    const request = globalThis.indexedDB.open(databaseName, 1);
    let legacy: string | null = null;
    let openFailure: unknown;
    request.onblocked = () => {
      openFailure = new Error("本地草稿数据库升级被其他页面占用，请关闭旧页面后重试。");
      reject(openFailure);
    };
    request.onupgradeneeded = () => {
      try {
        if (openFailure) throw openFailure;
        const envelopes = request.result.createObjectStore(envelopeStore, { keyPath: "taskId" });
        const bodies = request.result.createObjectStore(bodyStore);
        legacy = window.localStorage.getItem(legacyStorageKey);
        if (legacy === null) return;
        const previous: unknown = JSON.parse(legacy);
        if (!Array.isArray(previous)) throw new Error("旧版浏览器草稿无法识别，原始记录已保留。");
        // 导入和建库共用版本事务。磁盘写入失败时，旧数据仍完整保留，之后打开会重试迁移。
        for (const value of previous as LegacyEnvelope[]) {
          if (!value || typeof value.taskId !== "string" || !value.taskId) {
            throw new Error("旧版浏览器草稿缺少任务标识，原始记录已保留。");
          }
          const { taskId, anonymousCode, savedAt, expiresAt, syncStatus, syncMessage, encrypted } = value;
          envelopes.add({ taskId, anonymousCode, savedAt, expiresAt, syncStatus, syncMessage });
          if (encrypted !== undefined) bodies.add(encrypted, taskId);
        }
      } catch (error) {
        openFailure = error;
        request.transaction?.abort();
      }
    };
    request.onerror = () => reject(openFailure ?? request.error);
    request.onsuccess = () => {
      const database = request.result;
      database.onversionchange = () => database.close();
      if (openFailure) {
        database.close();
        return;
      }
      // 成功事件晚于升级事务提交；只清理刚刚迁移的版本，旧页面后续写入的副本继续保留。
      if (legacy !== null) {
        try {
          if (window.localStorage.getItem(legacyStorageKey) === legacy) window.localStorage.removeItem(legacyStorageKey);
        } catch { /* 旧副本保留不影响已提交的草稿。 */ }
      }
      resolve(database);
    };
  });
}

export function draftRequest<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

// 回调只等待该事务自己的请求。加密和网络操作在事务外完成，避免 IndexedDB 空闲时提前提交。
export async function withBrowserDraftStores<T>(
  mode: IDBTransactionMode,
  run: (envelopes: IDBObjectStore, bodies: IDBObjectStore) => Promise<T>
): Promise<T> {
  const database = await openDatabase();
  try {
    const transaction = database.transaction([envelopeStore, bodyStore], mode);
    const committed = new Promise<void>((resolve, reject) => {
      transaction.oncomplete = () => resolve();
      transaction.onabort = () => reject(transaction.error ?? new Error("本地草稿事务已取消。"));
    });
    try {
      const readOrWrite = async () => run(transaction.objectStore(envelopeStore), transaction.objectStore(bodyStore));
      const [result] = await Promise.all([readOrWrite(), committed]);
      return result;
    } catch (error) {
      try { transaction.abort(); } catch { /* 已结束的事务无需再次取消。 */ }
      throw error;
    }
  } finally {
    database.close();
  }
}
