CREATE TEMP TABLE capture_page_processing_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, tenant_id, exam_id, user_id, submission_id, page_id, capture_page_id, output_asset_id, template_id, run_id,
  gen_random_uuid() AS quality_id, gen_random_uuid() AS match_id
FROM pg_temp.registration_upload_intent_fixture;

INSERT INTO public.submission_page_quality_run(id,tenant_id,submission_id,submission_page_id,source_file_asset_id,
  source_sha256,processing_status,quality_status,profile_name,profile_version,profile_config_hash,metric_schema_version,report_schema_version,quality_report)
SELECT quality_id,tenant_id,submission_id,page_id,output_asset_id,repeat('b',64),'completed','review',
  'synthetic-quality','v1',repeat('c',64),'fixture-metric-v1','fixture-report-v1','{"blur":0.2}'::jsonb
FROM pg_temp.capture_page_processing_fixture;

UPDATE public.submission_page p SET latest_quality_run_id=f.quality_id
FROM pg_temp.capture_page_processing_fixture f WHERE p.tenant_id=f.tenant_id AND p.id=f.page_id;

INSERT INTO public.page_template_match_run(id,tenant_id,exam_id,capture_page_id,submission_page_id,source_file_asset_id,
  source_sha256,source_page_revision,processing_status,decision,selected_template_id,selected_template_content_hash,score,created_by)
SELECT match_id,tenant_id,exam_id,capture_page_id,page_id,output_asset_id,
  repeat('b',64),1,'completed','matched',template_id,repeat('c',64),0.9,user_id
FROM pg_temp.capture_page_processing_fixture;

CREATE TEMP TABLE capture_page_processing_history ON COMMIT PRESERVE ROWS AS
SELECT 'submission_page_quality_run'::text AS table_name, r.tenant_id, r.id, to_jsonb(r) AS payload
FROM pg_temp.capture_page_processing_fixture f JOIN public.submission_page_quality_run r ON r.id=f.quality_id
UNION ALL
SELECT 'page_template_match_run', r.tenant_id, r.id, to_jsonb(r)
FROM pg_temp.capture_page_processing_fixture f JOIN public.page_template_match_run r ON r.id=f.match_id
UNION ALL
SELECT 'page_registration_run', r.tenant_id, r.id, to_jsonb(r)
FROM pg_temp.capture_page_processing_fixture f JOIN public.page_registration_run r ON r.id=f.run_id;
