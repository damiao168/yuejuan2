-- 编排和证据校验使用当前租户。归档检查读取同一租户的运行和任务，维护连接仍可读取历史数据。
-- 旧外键只验证运行 ID。组合外键要求子任务和运行属于同一租户，异常历史关联须先核对后才能升级。
ALTER TABLE public.orchestration_run
  ADD CONSTRAINT orchestration_run_tenant_id_id_key UNIQUE (tenant_id,id);
ALTER TABLE public.agent_task
  ADD CONSTRAINT agent_task_tenant_orchestration_run_fkey
    FOREIGN KEY (tenant_id,orchestration_run_id) REFERENCES public.orchestration_run(tenant_id,id) NOT VALID;
ALTER TABLE public.agent_task VALIDATE CONSTRAINT agent_task_tenant_orchestration_run_fkey;
ALTER TABLE public.agent_task DROP CONSTRAINT agent_task_orchestration_run_id_fkey;

DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY['orchestration_run','agent_task','agent_job'] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', protected_table);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', protected_table);
    EXECUTE format(
      'CREATE POLICY edugrade_tenant_isolation ON public.%I FOR ALL
       USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id))',
      protected_table
    );
  END LOOP;
END $$;
