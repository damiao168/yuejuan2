import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { skipToken, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { App, type FormInstance } from "antd";
import { getBusinessCommandSession, isBusinessCommandSessionCurrent } from "../../api/businessCommand";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { getSeedPolicy, putSeedPolicy, type SeedPolicy } from "../../api/qualityOperations";

export type SeedPolicyFields = Pick<SeedPolicy, "rate" | "min_interval" | "max_interval"> & { enabled: boolean };

type Selection = { scope: string; questionId: string; attempt: number; open: boolean };

const emptyFields = { rate: undefined, min_interval: undefined, max_interval: undefined, enabled: false };
const defaultFields = { rate: 0.1, min_interval: 10, max_interval: 30, enabled: false };

function matchingPolicy(policy: SeedPolicy, examId: string, questionId: string) {
  if (policy.exam_id !== examId || policy.question_id !== questionId) {
    throw new Error("盲测策略与当前题目不一致，请重新读取。");
  }
  return policy;
}

function seedPolicyError(reason: unknown) {
  return getUserErrorMessage(reason, "盲测策略暂时无法读取或保存，请稍后重试");
}

export function useSeedPolicyDrawer({ authorization, examId, canManage, form, onSaved }: Readonly<{
  authorization: string;
  examId: string;
  canManage: boolean;
  form: FormInstance<SeedPolicyFields>;
  onSaved: () => void;
}>) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const [session] = useState(getBusinessCommandSession);
  const scope = JSON.stringify([authorization, examId]);
  const [selection, setSelection] = useState<Selection>();
  const chosen = canManage && selection?.scope === scope ? selection : undefined;
  const active = chosen?.open ? chosen : undefined;
  const activeRef = useRef(active);
  activeRef.current = active;
  const saving = useRef<Selection | undefined>(undefined);
  const [validating, setValidating] = useState<Selection>();

  // 每次重读建立独立查询，既能取消旧题请求，也不会把同一题上一次的修订当作当前可保存值。
  const queryKey = ["quality-dashboard", authorization, examId, "seed-policy", active?.questionId, active?.attempt];
  const policyQuery = useQuery({
    queryKey,
    queryFn: active ? async ({ signal }) => {
      try {
        const { policy } = await getSeedPolicy(examId, active.questionId, signal);
        return matchingPolicy(policy, examId, active.questionId);
      } catch (reason) {
        // 只有服务端明确未创建策略时才能以修订 0 保存，读取失败必须留在禁止编辑状态。
        if (reason instanceof ApiClientError && reason.status === 404) return null;
        throw reason;
      }
    } : skipToken,
    gcTime: 0,
    retry: false,
    refetchOnReconnect: false,
  });
  // 禁止离线时把保存排到重连以后。即使是同一账号，新登录也不能代发旧修订的表单。
  const changePolicy = useMutation({ retry: false, networkMode: "always", mutationFn: async ({ target, revision, values }: {
    target: Selection; revision: number; values: SeedPolicyFields;
  }) => {
    if (activeRef.current !== target || !isBusinessCommandSessionCurrent(session)) return;
    const { questionId } = target;
    const { policy } = await putSeedPolicy(examId, questionId, {
      rate: values.rate,
      min_interval: values.min_interval,
      max_interval: values.max_interval,
      status: values.enabled ? "active" : "paused",
      expected_revision: revision,
    });
    return matchingPolicy(policy, examId, questionId);
  } });
  const policy = policyQuery.data;
  const ready = Boolean(active) && policyQuery.isSuccess && !policyQuery.isFetching;
  const readError = policyQuery.isError ? seedPolicyError(policyQuery.error) : "";

  useLayoutEffect(() => {
    if (ready) form.setFieldsValue(policy ? { ...policy, enabled: policy.status === "active" } : defaultFields);
  }, [form, policy, ready]);

  useEffect(() => {
    if (readError) message.error(readError);
  }, [message, readError]);

  useLayoutEffect(() => () => { activeRef.current = undefined; }, []);

  function select(questionId: string) {
    if (!canManage || !examId || !questionId) return;
    const next = { scope, questionId, attempt: (selection?.attempt ?? 0) + 1, open: true };
    activeRef.current = next;
    form.setFieldsValue(emptyFields);
    setSelection(next);
  }

  function close() {
    activeRef.current = undefined;
    setValidating(undefined);
    setSelection(value => value && { ...value, open: false });
  }

  async function save() {
    if (!active || !ready || saving.current || activeRef.current !== active) return;
    saving.current = active;
    setValidating(active);
    try {
      const values = await form.validateFields();
      // 表单校验会等待异步任务。期间切题或关窗时，原提交不得进入保存接口。
      if (activeRef.current !== active) return;
      const saved = await changePolicy.mutateAsync({ target: active, revision: policy?.revision ?? 0, values });
      if (!saved || activeRef.current !== active || !isBusinessCommandSessionCurrent(session)) return;
      client.setQueryData(queryKey, saved);
      message.success("盲测策略已保存");
      onSaved();
    } catch (reason) {
      if (activeRef.current === active) message.error(seedPolicyError(reason));
    } finally {
      if (saving.current === active) saving.current = undefined;
      if (activeRef.current) setValidating(value => value === active ? undefined : value);
    }
  }

  return { open: Boolean(active), questionId: chosen?.questionId ?? "", policy, ready, readError,
    loading: Boolean(active) && (policyQuery.isFetching || validating === active || changePolicy.isPending), select, close, save };
}
