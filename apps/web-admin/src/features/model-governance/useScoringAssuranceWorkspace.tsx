import { App, type FormInstance } from "antd";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { isBusinessCommandSessionCurrent } from "../../api/businessCommand";
import { createScoringAssuranceApi } from "../../api/scoringAssurance";
import type { AssuranceScope } from "./assuranceQuery";
import { asErrorMessage, type AssuranceDraft, type ScoringAssuranceProps } from "./scoringAssuranceModel";

type Current = () => boolean;

export type AssuranceWorkspace = ReturnType<typeof useScoringAssuranceWorkspace>;

// 四个区域各自管理查询与表单。学校切换、材料入口和提交互斥只看这一份工作区状态。
export function useScoringAssuranceWorkspace(scope: AssuranceScope, { onDirtyChange, onSavingChange }: ScoringAssuranceProps) {
  const api = useMemo(() => createScoringAssuranceApi(scope.tenantID), [scope.tenantID]);
  const { message } = App.useApp();
  const mounted = useRef(false);
  const saving = useRef(false);
  const [actioning, setActioning] = useState(false);
  const [draft, setDraft] = useState<AssuranceDraft>();
  const active = useRef<AssuranceDraft | undefined>(undefined);
  const isCurrent = () => mounted.current && isBusinessCommandSessionCurrent(scope.session);

  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const dirty = Boolean(draft);
  useEffect(() => { onDirtyChange?.(dirty); }, [dirty, onDirtyChange]);
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);
  useEffect(() => () => onSavingChange?.(false), [onSavingChange]);

  const openDraft = useCallback((next: AssuranceDraft) => {
    active.current = next;
    setDraft(next);
  }, []);

  const closeDraft = useCallback(() => {
    active.current = undefined;
    setDraft(undefined);
  }, []);

  const discardReportDraft = useCallback(() => {
    // 列表拒绝读取时，评测和校准子组件会一起卸载。连同正在等列表刷新的提交一起作废，
    // 否则旧回执可能在恢复读取后重开材料导入。准入和分歧有各自的权限，不受影响。
    const kind = active.current?.kind;
    if (kind === "evaluation" || kind === "observation" || kind === "import" || kind === "calibration") closeDraft();
  }, [closeDraft]);

  async function run(work: (current: Current) => Promise<void>, expected?: AssuranceDraft) {
    // 保存成功可以先收起抽屉再重读列表。手动关闭或重开同一对象则使旧操作失效。
    const current = () => isCurrent() && (!expected || active.current === expected);
    if (!current() || saving.current) return;
    saving.current = true;
    setActioning(true);
    onSavingChange?.(true);
    try {
      await work(current);
    } catch (reason) {
      if (current()) message.error(asErrorMessage(reason));
    } finally {
      saving.current = false;
      if (isCurrent()) {
        setActioning(false);
        onSavingChange?.(false);
      }
    }
  }

  async function submit<T>(kind: AssuranceDraft["kind"], form: FormInstance<T>,
    save: (values: T, current: Current, accept: () => void) => Promise<void>) {
    if (draft?.kind !== kind) return;
    await run(async current => {
      // 异步校验也占用提交锁。校验提示由表单显示，写入失败保留当前输入供手动重试。
      const values = await form.validateFields().catch(() => undefined);
      if (values && current()) await save(values, current, () => { if (current()) setDraft(undefined); });
    }, draft);
  }

  return { ...scope, api, isCurrent, message, actioning, run, submit, draft, openDraft, closeDraft, discardReportDraft };
}
