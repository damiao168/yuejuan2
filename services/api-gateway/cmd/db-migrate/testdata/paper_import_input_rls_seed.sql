SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE paper_import_input_history ON COMMIT PRESERVE ROWS AS
SELECT ''::text AS table_name, id, tenant_id, to_jsonb(p) AS payload
FROM public.paper_import_parse_input p WHERE false;

DO $$
DECLARE f pg_temp.release_evidence_fixture%ROWTYPE;
DECLARE job_id uuid;
DECLARE run_id uuid;
BEGIN
  FOR f IN SELECT * FROM pg_temp.release_evidence_fixture ORDER BY n LOOP
    INSERT INTO public.paper_import_job (tenant_id,exam_id,exam_paper_id,paper_file_asset_id,answer_file_asset_id,
      status,subject,created_by,current_generation,source_revision)
    VALUES (f.tenant_id,f.exam_id,f.paper_id,f.source_asset_id,f.source_asset_id,
      'processing','physics',f.actor_id,1,'frozen-materials') RETURNING id INTO job_id;
    INSERT INTO public.paper_import_run (tenant_id,paper_import_id,generation,command_id,command_type,actor_id,
      source_revision,status,dispatch_status,command_request_hash)
    VALUES (f.tenant_id,job_id,1,'historical-command','create',f.actor_id,
      'frozen-materials','processing','queued',repeat('a',64)) RETURNING id INTO run_id;

    WITH saved AS (
      INSERT INTO public.paper_import_parse_input (tenant_id,paper_import_id,run_id,generation,source_revision,
        input_hash,documents,pages,extra_issues,created_by)
      VALUES (f.tenant_id,job_id,run_id,1,'frozen-materials',repeat('b',64),
        jsonb_build_array(jsonb_build_object('fixture',f.n)),
        jsonb_build_array(jsonb_build_object('file_asset_id',f.source_asset_id)),'[]',f.actor_id)
      RETURNING *
    )
    INSERT INTO pg_temp.paper_import_input_history SELECT 'paper_import_parse_input',id,tenant_id,to_jsonb(saved) FROM saved;
    WITH saved AS (
      INSERT INTO public.paper_import_formula_input (tenant_id,paper_import_id,run_id,generation,source_revision,
        policy_hash,documents,pages,extra_issues,result,status,created_by,completed_at)
      VALUES (f.tenant_id,job_id,run_id,1,'frozen-materials',repeat('c',64),
        jsonb_build_array(jsonb_build_object('fixture',f.n)),
        jsonb_build_array(jsonb_build_object('file_asset_id',f.source_asset_id)),'[]',
        CASE WHEN f.n=1 THEN '{"marker":"historical-formula"}'::jsonb END,
        CASE WHEN f.n=1 THEN 'review_required' ELSE 'pending' END,f.actor_id,
        CASE WHEN f.n=1 THEN now() END)
      RETURNING *
    )
    INSERT INTO pg_temp.paper_import_input_history SELECT 'paper_import_formula_input',id,tenant_id,to_jsonb(saved) FROM saved;
  END LOOP;
END $$;
