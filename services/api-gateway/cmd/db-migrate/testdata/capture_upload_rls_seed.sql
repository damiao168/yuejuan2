CREATE TEMP TABLE capture_upload_rls_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,exam_id,batch_id,gen_random_uuid() AS upload_id,
  convert_to('legacy checkpoint '||n,'UTF8') AS payload
FROM pg_temp.capture_decode_intent_fixture;

INSERT INTO public.capture_upload_session(id,tenant_id,exam_id,capture_batch_id,idempotency_key,original_name,content_type,
  expected_sha256,total_size,chunk_size,confirmed_offset,status,completion_token,completion_lease_until)
SELECT upload_id,tenant_id,exam_id,batch_id,'synthetic-before-upload-rls','source.pdf','application/pdf',
  encode(sha256(CASE WHEN n=1 THEN payload||decode('7a','hex') ELSE payload END),'hex'),
  octet_length(payload)+CASE WHEN n=1 THEN 1 ELSE 0 END,octet_length(payload),octet_length(payload),
  CASE WHEN n=1 THEN 'uploading' ELSE 'finalizing' END,
  CASE WHEN n=2 THEN gen_random_uuid() END,CASE WHEN n=2 THEN now()+interval '10 minutes' END
FROM pg_temp.capture_upload_rls_fixture;

INSERT INTO public.capture_upload_chunk(tenant_id,capture_upload_session_id,offset_bytes,size_bytes,chunk_sha256,payload)
SELECT tenant_id,upload_id,0,octet_length(payload),encode(sha256(payload),'hex'),payload
FROM pg_temp.capture_upload_rls_fixture;

CREATE TEMP TABLE capture_upload_rls_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,f.tenant_id,f.upload_id,to_jsonb(s) AS session_payload,to_jsonb(p) AS chunk_payload
FROM pg_temp.capture_upload_rls_fixture f
JOIN public.capture_upload_session s ON s.tenant_id=f.tenant_id AND s.id=f.upload_id
JOIN public.capture_upload_chunk p ON p.tenant_id=f.tenant_id AND p.capture_upload_session_id=f.upload_id;
