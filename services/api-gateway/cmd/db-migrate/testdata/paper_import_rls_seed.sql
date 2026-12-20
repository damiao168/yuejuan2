CREATE TEMP TABLE paper_import_workflow_fixture ON COMMIT PRESERVE ROWS AS
SELECT f.n,f.tenant_id,f.actor_id,f.exam_id,f.source_asset_id,j.id AS job_id,r.id AS run_id,
  gen_random_uuid() AS active_source_id,gen_random_uuid() AS removed_source_id
FROM pg_temp.release_evidence_fixture f
JOIN public.paper_import_job j ON j.tenant_id=f.tenant_id AND j.exam_id=f.exam_id AND j.source_revision='frozen-materials'
JOIN public.paper_import_run r ON r.tenant_id=j.tenant_id AND r.paper_import_id=j.id AND r.generation=1;

INSERT INTO public.paper_import_source(id,tenant_id,paper_import_id,file_asset_id,document_index,role_hint,processing_status,deleted_at)
SELECT active_source_id,tenant_id,job_id,source_asset_id,0,'question','processing',NULL::timestamptz
FROM pg_temp.paper_import_workflow_fixture
UNION ALL
SELECT removed_source_id,tenant_id,job_id,source_asset_id,0,'mixed','processed',now()
FROM pg_temp.paper_import_workflow_fixture WHERE n=1;

-- 旧代次保留当时的来源，当前代次有独立的来源顺序与派发状态。
UPDATE public.paper_import_run r
SET source_snapshot=jsonb_build_array(jsonb_build_object(
      'id',CASE WHEN f.n=1 THEN f.removed_source_id ELSE f.active_source_id END,
      'file_asset_id',f.source_asset_id,'document_index',0,
      'role_hint',CASE WHEN f.n=1 THEN 'mixed' ELSE 'question' END)),
    status=CASE WHEN f.n=1 THEN 'superseded' ELSE r.status END
FROM pg_temp.paper_import_workflow_fixture f WHERE r.tenant_id=f.tenant_id AND r.id=f.run_id;

INSERT INTO public.paper_import_run(tenant_id,paper_import_id,generation,command_id,command_type,actor_id,
  source_revision,status,dispatch_status,command_request_hash,source_snapshot)
SELECT tenant_id,job_id,2,'historical-replacement','replace_sources',actor_id,
  'replacement-materials','processing','pending',repeat('c',64),
  jsonb_build_array(jsonb_build_object('id',active_source_id,'file_asset_id',source_asset_id,'document_index',0,'role_hint','question'))
FROM pg_temp.paper_import_workflow_fixture WHERE n=1;

UPDATE public.paper_import_job j SET current_generation=2,source_revision='replacement-materials'
FROM pg_temp.paper_import_workflow_fixture f WHERE j.tenant_id=f.tenant_id AND j.id=f.job_id AND f.n=1;

CREATE TEMP TABLE paper_import_workflow_history ON COMMIT PRESERVE ROWS AS
SELECT 'paper_import_job'::text AS table_name,j.id,j.tenant_id,to_jsonb(j) AS payload
FROM public.paper_import_job j JOIN pg_temp.paper_import_workflow_fixture f ON j.tenant_id=f.tenant_id AND j.id=f.job_id
UNION ALL
SELECT 'paper_import_run',r.id,r.tenant_id,to_jsonb(r)
FROM public.paper_import_run r JOIN pg_temp.paper_import_workflow_fixture f ON r.tenant_id=f.tenant_id AND r.paper_import_id=f.job_id
UNION ALL
SELECT 'paper_import_source',s.id,s.tenant_id,to_jsonb(s)
FROM public.paper_import_source s JOIN pg_temp.paper_import_workflow_fixture f ON s.tenant_id=f.tenant_id AND s.paper_import_id=f.job_id;
