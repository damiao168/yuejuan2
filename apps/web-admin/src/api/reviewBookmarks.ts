import { EduGradeApi, type operations } from "@edugrade/sdk";
import { apiClient } from "./client";

export type {
  PersonalReviewBookmark,
  PersonalReviewBookmarkAcknowledgement as PersonalReviewBookmarkAck,
  PersonalReviewBookmarkContext,
  PersonalReviewBookmarkListItem as PersonalReviewBookmarkItem,
  PersonalReviewBookmarkListResponse as PersonalReviewBookmarkList,
} from "@edugrade/sdk";

type BookmarkQuery = NonNullable<operations["listPersonalReviewBookmarks"]["args"]["query"]>;
export type PersonalReviewBookmarkFilter = Omit<BookmarkQuery, "cursor" | "limit" | "state"> & {
  state?: BookmarkQuery["state"] | "";
};

// 私人阅卷材料不能复用浏览器缓存，写入仍由调用方传入本次意图的幂等键。
const bookmarkApi = new EduGradeApi({
  request: (path, options) => apiClient.request(path, options?.method === "GET" ? { ...options, cache: "no-store" } : options),
  requestBlob: (path, options) => apiClient.requestBlob(path, { ...options, cache: "no-store" }),
});
// 与后端 strings.TrimSpace 的 Unicode 空白范围一致；JS trim 还会移除 BOM，却不移除 NEL。
// 兼容旧版说明载荷的计数规则；当前标记界面已移除说明输入，仅发送空字符串。
export function normalizeReviewBookmarkReason(text: string) {
  return text.replace(/\r\n?/g, "\n").replace(/^[\u0009-\u000d\u0020\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+|[\u0009-\u000d\u0020\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+$/g, "");
}
export const reviewBookmarkCodePointLength = (text: string) => Array.from(normalizeReviewBookmarkReason(text)).length;
export function getPersonalReviewBookmark(taskId: string, signal?: AbortSignal) {
  return bookmarkApi.getPersonalReviewBookmarkState({ path: { taskId }, signal });
}
export function listPersonalReviewBookmarks(filter: PersonalReviewBookmarkFilter, cursor = "", signal?: AbortSignal) {
  const { state, ...fields } = filter;
  return bookmarkApi.listPersonalReviewBookmarks({ query: { limit: 50, ...fields, state: state || undefined, cursor }, signal });
}
// 命令键由功能内存中的意图提供；不经过持久化业务命令或通用请求载荷缓存。
export function putPersonalReviewBookmark(taskId: string, reason: string, revision: number, commandId: string, signal?: AbortSignal) {
  return bookmarkApi.putPersonalReviewBookmark({
    path: { taskId }, headers: { "Idempotency-Key": commandId }, body: { reason, expected_revision: revision }, signal,
  });
}
export function deletePersonalReviewBookmark(id: string, revision: number, commandId: string, signal?: AbortSignal) {
  return bookmarkApi.deletePersonalReviewBookmark({
    path: { bookmarkId: id }, headers: { "Idempotency-Key": commandId }, body: { expected_revision: revision }, signal,
  });
}
export function getPersonalReviewBookmarkCleanup(signal?: AbortSignal) {
  return bookmarkApi.listUnavailablePersonalReviewBookmarks({ signal });
}
export function getPersonalReviewBookmarkContext(id: string, signal?: AbortSignal) {
  return bookmarkApi.getPersonalReviewBookmarkContext({ path: { bookmarkId: id }, signal });
}
export function getPersonalReviewBookmarkImage(id: string, version: string, signal?: AbortSignal) {
  return bookmarkApi.getPersonalReviewBookmarkImage({ path: { bookmarkId: id }, query: { version }, signal });
}
