-- 复用采集迁移夹具的两个租户、考试、文件和已落地解码资产，建立配准所依赖的业务链。
CREATE TEMP TABLE registration_upload_intent_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,school_id,user_id,exam_id,batch_id,file_id,source_asset_id,output_asset_id,
  gen_random_uuid() AS submission_id,gen_random_uuid() AS page_id,gen_random_uuid() AS capture_page_id,
  gen_random_uuid() AS paper_id,gen_random_uuid() AS template_id,gen_random_uuid() AS question_id,
  gen_random_uuid() AS run_id,gen_random_uuid() AS task_id,gen_random_uuid() AS legacy_asset_id
FROM pg_temp.capture_decode_intent_fixture;

INSERT INTO public.submission(id,tenant_id,exam_id,source_type,status,collected_by)
SELECT submission_id,tenant_id,exam_id,'pdf_upload','pages_uploaded',user_id FROM pg_temp.registration_upload_intent_fixture;
INSERT INTO public.submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status)
SELECT page_id,tenant_id,submission_id,output_asset_id,1,'accepted' FROM pg_temp.registration_upload_intent_fixture;
INSERT INTO public.capture_page(id,tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,submission_page_id,
  assigned_page_no,sequence_no,decoded_file_asset_id,status)
SELECT capture_page_id,tenant_id,batch_id,file_id,1,submission_id,page_id,1,1,output_asset_id,'registration'
FROM pg_temp.registration_upload_intent_fixture;
INSERT INTO public.exam_paper(id,tenant_id,exam_id,file_asset_id,version_no,status,uploaded_by)
SELECT paper_id,tenant_id,exam_id,source_asset_id,1,'draft',user_id FROM pg_temp.registration_upload_intent_fixture;
INSERT INTO public.question(id,tenant_id,exam_id,exam_paper_id,question_no,question_type,score,sort_order,status)
SELECT question_id,tenant_id,exam_id,paper_id,'Q1','short_answer',10,1,'active' FROM pg_temp.registration_upload_intent_fixture;
INSERT INTO public.answer_sheet_template(id,tenant_id,exam_id,exam_paper_id,version_no,name,status,
  page_count,layout,content_hash,created_by,locked_by,locked_at)
SELECT template_id,tenant_id,exam_id,paper_id,1,'Synthetic registration template','locked',1,'{}',repeat('c',64),user_id,user_id,now()
FROM pg_temp.registration_upload_intent_fixture;
INSERT INTO public.agent_worker_task(id,tenant_id,task_type,queue_name,source_type,source_id,status,payload,
  payload_schema_version,idempotency_key,attempt_count,worker_service,worker_instance_id,lease_token,lease_expires_at,created_by)
SELECT task_id,tenant_id,'page_registration','page-processing','page_registration_run',run_id,'running',
  jsonb_build_object('template_id',template_id,'template_content_hash',repeat('c',64),'file_asset_id',output_asset_id,'page_no',1),
  'page-registration-v1','historical-registration',1,'page-processing','fixture-worker','synthetic-lease',now()+interval '10 minutes',user_id
FROM pg_temp.registration_upload_intent_fixture;
INSERT INTO public.page_registration_run(id,tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,
  template_id,template_content_hash,page_no,processing_status,profile_version,runtime_task_id,attempt_no)
SELECT run_id,tenant_id,capture_page_id,page_id,output_asset_id,repeat('b',64),template_id,repeat('c',64),1,
  'processing','synthetic-v1',task_id,1 FROM pg_temp.registration_upload_intent_fixture;

-- 老代理裁图可能有考试和所属运行，但从未写入答卷列。结果事务仍可检查同范围并复用。
INSERT INTO public.file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,
  size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
SELECT legacy_asset_id,tenant_id,school_id,exam_id,'answer_segment_crop',run_id,'legacy.png','image/png',1024,
  repeat('d',64),'registration-fixture',legacy_asset_id::text,'private',user_id,'active'
FROM pg_temp.registration_upload_intent_fixture;

CREATE TEMP TABLE registration_upload_intent_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,to_jsonb(r) AS run_payload,to_jsonb(t) AS task_payload,to_jsonb(a) AS asset_payload
FROM pg_temp.registration_upload_intent_fixture f
JOIN public.page_registration_run r ON r.id=f.run_id
JOIN public.agent_worker_task t ON t.id=f.task_id
JOIN public.file_asset a ON a.id=f.legacy_asset_id;
