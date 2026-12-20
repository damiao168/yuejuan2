-- 000196 的试改只按运行 ID 引用，不能排除另一租户的运行。先验证历史归属，失败时整份迁移回滚，保留原记录待核实。
-- 已有 idx_scoring_ai_trial_run 以租户和运行 ID 开头，可供组合外键检查使用。
ALTER TABLE public.scoring_ai_trial
  ADD CONSTRAINT scoring_ai_trial_tenant_run_fkey
    FOREIGN KEY (tenant_id,scoring_run_id) REFERENCES public.scoring_run(tenant_id,id) NOT VALID;
ALTER TABLE public.scoring_ai_trial VALIDATE CONSTRAINT scoring_ai_trial_tenant_run_fkey;
ALTER TABLE public.scoring_ai_trial DROP CONSTRAINT scoring_ai_trial_scoring_run_id_fkey;

-- 协调器只在维护范围发现待恢复和待取消的运行，处理每条记录时再绑定其租户。
ALTER TABLE public.scoring_run ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.scoring_run FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.scoring_run FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
