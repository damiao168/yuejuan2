SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE reconciliation_finding_tenants ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS id FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT id,id,id::text,'Synthetic finding tenant','active' FROM pg_temp.reconciliation_finding_tenants;

-- 同一轮历史巡检可以记录多个租户及没有归属的对象。后续比对完整记录。
CREATE TEMP TABLE reconciliation_finding_run ON COMMIT PRESERVE ROWS AS
SELECT gen_random_uuid() AS id;
INSERT INTO public.file_reconciliation_run(id,mode,status,finding_count,repaired_count,completed_at)
SELECT id,'repair','completed',3,1,now() FROM pg_temp.reconciliation_finding_run;
INSERT INTO public.file_reconciliation_finding(run_id,tenant_id,storage_bucket,storage_key,code,detail,repaired)
SELECT run.id, tenant.id, 'synthetic-reconciliation', scope.storage_key, scope.code,
       jsonb_build_object('synthetic_case',scope.n), scope.n=1
FROM pg_temp.reconciliation_finding_run run
CROSS JOIN (VALUES(1,'prior-a','object_missing'),(2,'prior-b','object_missing'),(3,'prior-orphan','orphan_object')) AS scope(n,storage_key,code)
LEFT JOIN pg_temp.reconciliation_finding_tenants tenant ON tenant.n=scope.n;

CREATE TEMP TABLE reconciliation_finding_history ON COMMIT PRESERVE ROWS AS
SELECT finding.id,finding.run_id,finding.tenant_id,to_jsonb(finding) AS payload
FROM public.file_reconciliation_finding finding JOIN pg_temp.reconciliation_finding_run run ON run.id=finding.run_id;
