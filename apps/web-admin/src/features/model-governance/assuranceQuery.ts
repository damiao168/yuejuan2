import { useMutation } from "@tanstack/react-query";
import { assertBusinessCommandSession, BusinessCommandSessionChangedError, type BusinessCommandSession } from "../../api/businessCommand";
import { ApiClientError } from "../../api/client";

export type AssuranceScope = Readonly<{ authorization: string; tenantID: string; session: BusinessCommandSession }>;

// 代管学校不一定是登录租户。同一人解锁后也要从本次会话重新取证。
export function assuranceKey(scope: AssuranceScope, resource: string, ...ids: unknown[]) {
  return ["scoring-assurance", scope.authorization, scope.session.generation, scope.tenantID, resource, ...ids] as const;
}

export const assuranceReads = {
  staleTime: 0,
  gcTime: 0,
  retry: false,
  networkMode: "always",
  refetchOnWindowFocus: false,
  refetchOnReconnect: false,
} as const;

export async function readAssurance<T>(scope: AssuranceScope, signal: AbortSignal, load: () => Promise<T>) {
  assertBusinessCommandSession(scope.session);
  const data = await load();
  signal.throwIfAborted();
  assertBusinessCommandSession(scope.session);
  return data;
}

export function useAssuranceMutation<Input, Output>(
  scope: AssuranceScope & { isCurrent: () => boolean },
  operation: string,
  send: (input: Input) => Promise<Output>,
) {
  // 断网时本次尝试直接返回错误。禁止重连后补发，尤其不能借用解锁后的登录凭据。
  return useMutation({
    mutationKey: assuranceKey(scope, operation),
    gcTime: 0, retry: false, networkMode: "always",
    mutationFn: async (input: Input) => {
      if (!scope.isCurrent()) throw new BusinessCommandSessionChangedError();
      const result = await send(input);
      if (!scope.isCurrent()) throw new BusinessCommandSessionChangedError();
      return result;
    },
  }).mutateAsync;
}

export class AssuranceScopeError extends Error {}

export function checkSchool(tenantID: string, item: { tenant_id?: string }) {
  // 部分历史报告不返回学校字段，显式返回了其他学校的记录则整批拒绝。
  if (item.tenant_id !== undefined && item.tenant_id !== tenantID) throw new AssuranceScopeError("返回记录与当前学校不一致，请重新选择学校");
}

export function deniedAssurance(error: unknown) {
  return error instanceof AssuranceScopeError || (error instanceof ApiClientError && [401, 403].includes(error.status));
}
