SET LOCAL search_path = public, pg_temp;

CREATE TEMP TABLE capture_decode_intent_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS school_id,gen_random_uuid() AS user_id,
  gen_random_uuid() AS exam_id,gen_random_uuid() AS batch_id,gen_random_uuid() AS source_asset_id,
  gen_random_uuid() AS file_id,gen_random_uuid() AS task_id,gen_random_uuid() AS output_asset_id
FROM generate_series(1,2) AS n;

INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic decode upload tenant','active' FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.school(id,tenant_id,code,name,status)
SELECT school_id,tenant_id,school_id::text,'Synthetic decode upload school','active' FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
SELECT user_id,tenant_id,school_id,'decode-upload','Synthetic operator','unused','active' FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
SELECT exam_id,tenant_id,school_id,'Synthetic decode upload exam','physics','quiz',10,'collecting',
  'human_review_required','manual_after_confirmation',user_id FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.capture_batch(id,tenant_id,exam_id,name,source_type,status,operator_id)
SELECT batch_id,tenant_id,exam_id,'Synthetic PDF capture batch','web_upload','processing',user_id FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,
  size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
SELECT source_asset_id,tenant_id,school_id,exam_id,'capture_batch',batch_id,'synthetic.pdf','application/pdf',
  500,repeat('a',64),'capture-decode-fixture',source_asset_id::text,'private',user_id,'active' FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,status,idempotency_key,uploaded_by)
SELECT file_id,tenant_id,batch_id,source_asset_id,'synthetic.pdf','application/pdf',repeat('a',64),500,'processing','legacy-pdf',user_id
FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.agent_worker_task(id,tenant_id,task_type,queue_name,source_type,source_id,status,payload,payload_schema_version,
  idempotency_key,attempt_count,worker_service,worker_instance_id,lease_token,lease_expires_at,created_by)
SELECT task_id,tenant_id,'capture_file_decode','page-processing','capture_file',file_id,'running',
  jsonb_build_object('capture_file_id',file_id,'file_asset_id',source_asset_id,'exam_id',exam_id,'max_pages',500),
  'capture-file-decode-v1','legacy-decode',2,'page-processing','fixture-instance','synthetic-current-lease',now()+interval '5 minutes',user_id
FROM pg_temp.capture_decode_intent_fixture;
INSERT INTO public.agent_worker_task_attempt(tenant_id,task_id,attempt_no,worker_service,worker_instance_id,lease_token,status,completed_at)
SELECT tenant_id,task_id,1,'page-processing','fixture-instance','synthetic-prior-lease','lease_expired',now()-interval '31 days'
FROM pg_temp.capture_decode_intent_fixture;

-- 预置代理路径留下的活跃资产。以后两个合法页号可解析为同一实际资产。
INSERT INTO public.file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,
  size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
SELECT output_asset_id,tenant_id,school_id,exam_id,'capture_page_decoded',file_id,'synthetic.png','image/png',
  1024,repeat('b',64),'capture-decode-fixture',output_asset_id::text,'private',user_id,'active' FROM pg_temp.capture_decode_intent_fixture;

CREATE TEMP TABLE capture_decode_intent_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,to_jsonb(t) AS task_payload,to_jsonb(c) AS file_payload,to_jsonb(a) AS attempt_payload
FROM pg_temp.capture_decode_intent_fixture f
JOIN public.agent_worker_task t ON t.id=f.task_id
JOIN public.capture_file c ON c.id=f.file_id
JOIN public.agent_worker_task_attempt a ON a.tenant_id=f.tenant_id AND a.task_id=f.task_id AND a.attempt_no=1;
