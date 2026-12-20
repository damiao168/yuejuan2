import { infiniteQueryOptions, type QueryClient } from "@tanstack/react-query";
import { listPlatformSchools, type PlatformSchoolListFilter } from "../../../api/platformSchools";

export type PlatformSchoolCriteria = Omit<PlatformSchoolListFilter, "cursor">;

export function platformSchoolListOptions(authorization: string, filter: Readonly<PlatformSchoolCriteria>) {
  return infiniteQueryOptions({
    // 游标属于同一账号授权及筛选条件，只作为当前查询的分页参数。
    queryKey: ["platform-schools", authorization, filter] as const,
    initialPageParam: "",
    queryFn: ({ queryKey: [, , criteria], pageParam, signal }) =>
      listPlatformSchools({ ...criteria, cursor: pageParam || undefined }, signal),
    getNextPageParam: (page) => page.has_more ? page.next_cursor || undefined : undefined,
    retry: false,
    staleTime: 0,
    // 筛选离开后丢弃分页，返回该筛选时从第一页重新读。
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
}

export async function refreshPlatformSchoolList(client: QueryClient, options: ReturnType<typeof platformSchoolListOptions>) {
  const match = { queryKey: options.queryKey, exact: true };
  const query = client.getQueryCache().find(match);
  // 启停和创建完成时页面可能已离开或换了筛选，只刷新仍在使用的查询。
  if (!query?.isActive()) return;
  await client.cancelQueries(match);
  if (!query.isActive()) return;
  // 刷新只读第一页。成功后替换旧分页，失败时保留已加载数据并让当前页面提示。
  await client.fetchInfiniteQuery({ ...options, pages: 1 }).catch(() => undefined);
}
