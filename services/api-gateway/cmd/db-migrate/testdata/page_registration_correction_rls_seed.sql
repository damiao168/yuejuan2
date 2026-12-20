CREATE TEMP TABLE page_registration_correction_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,school_id,user_id,exam_id,capture_page_id,template_id,run_id,
  gen_random_uuid() AS correction_id,gen_random_uuid() AS preview_asset_id,
  '[{"x":0.1,"y":0.1},{"x":0.9,"y":0.1},{"x":0.9,"y":0.9},{"x":0.1,"y":0.9}]'::jsonb AS points
FROM pg_temp.registration_upload_intent_fixture;

UPDATE public.page_registration_run r
SET processing_status='completed',match_status='needs_review'
FROM pg_temp.page_registration_correction_fixture f WHERE r.tenant_id=f.tenant_id AND r.id=f.run_id;

-- 已生成的预览通过资产归属关联同一校正；另一租户保留尚未提交预览的草稿。
INSERT INTO public.file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,
  size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
SELECT preview_asset_id,tenant_id,school_id,exam_id,'page_registration_correction_preview',correction_id,
  'preview.png','image/png',1024,repeat('a',64),'registration-correction-fixture',
  preview_asset_id::text,'private',user_id,'active'
FROM pg_temp.page_registration_correction_fixture WHERE n=1;

INSERT INTO public.page_registration_correction(id,tenant_id,capture_page_id,base_registration_run_id,
  source_page_revision,template_id,template_content_hash,page_no,source_points,template_points,status,revision,attempt_count,
  points_hash,preview_registered_file_asset_id,source_to_template_matrix,template_to_source_matrix,validation_report,created_by,expires_at)
SELECT f.correction_id,f.tenant_id,f.capture_page_id,f.run_id,p.revision,f.template_id,repeat('c',64),1,
  f.points,f.points,CASE WHEN f.n=1 THEN 'preview_ready' ELSE 'draft' END,
  CASE WHEN f.n=1 THEN 3 ELSE 1 END,CASE WHEN f.n=1 THEN 1 ELSE 0 END,
  repeat('d',64),CASE WHEN f.n=1 THEN f.preview_asset_id END,
  CASE WHEN f.n=1 THEN '[[1,0,0],[0,1,0],[0,0,1]]'::jsonb ELSE '[]'::jsonb END,
  CASE WHEN f.n=1 THEN '[[1,0,0],[0,1,0],[0,0,1]]'::jsonb ELSE '[]'::jsonb END,
  CASE WHEN f.n=1 THEN '{"valid":true}'::jsonb ELSE '{}'::jsonb END,f.user_id,now()+interval '15 minutes'
FROM pg_temp.page_registration_correction_fixture f
JOIN public.capture_page p ON p.tenant_id=f.tenant_id AND p.id=f.capture_page_id;

CREATE TEMP TABLE page_registration_correction_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,f.tenant_id,f.correction_id,to_jsonb(c) AS payload
FROM pg_temp.page_registration_correction_fixture f
JOIN public.page_registration_correction c ON c.tenant_id=f.tenant_id AND c.id=f.correction_id;
