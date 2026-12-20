import { queryOptions } from "@tanstack/react-query";
import { getProcessingExceptionContext } from "../../../api/processing";

export const processingReadOptions = {
  staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false
} as const;

export function processingScopeKey(authorization: string, examId: string) {
  return ["processing-operations", authorization, examId] as const;
}

export class ProcessingExceptionMismatch extends Error {
  constructor() { super("异常页面已变化，请重新选择"); }
}

export function processingExceptionContextOptions(authorization: string, examId: string, id: string) {
  return queryOptions({
    ...processingReadOptions,
    queryKey: [...processingScopeKey(authorization, examId), "context", id] as const,
    // 异常深链和证据窗口共用同一授权快照，打开窗口时无需再读一次已核验的元数据。
    refetchOnMount: false,
    queryFn: async ({ signal }) => {
      const { exception_context: context } = await getProcessingExceptionContext(id, signal);
      if (context.exception.id !== id || context.exception.exam_id !== examId) {
        throw new ProcessingExceptionMismatch();
      }
      return context;
    }
  });
}
