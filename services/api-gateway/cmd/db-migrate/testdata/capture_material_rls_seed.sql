CREATE TEMP TABLE capture_material_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,user_id,exam_id,batch_id,file_id,source_asset_id,output_asset_id,
  capture_page_id,gen_random_uuid() AS operation_id
FROM pg_temp.registration_upload_intent_fixture;

-- 人工处理已生成审计事实，页面仍保留旧配准运行及答卷页的来源引用。
INSERT INTO public.capture_operation(id,tenant_id,capture_batch_id,operation,target_type,target_id,actor_id,before_state,after_state)
SELECT operation_id,tenant_id,batch_id,'page_match','capture_page',capture_page_id,user_id,
  '{"assigned_page_no":null}'::jsonb,'{"assigned_page_no":1}'::jsonb
FROM pg_temp.capture_material_fixture;

CREATE TEMP TABLE capture_material_history ON COMMIT PRESERVE ROWS AS
SELECT 'capture_batch'::text AS table_name,b.tenant_id,b.id,to_jsonb(b) AS payload
FROM pg_temp.capture_material_fixture f JOIN public.capture_batch b ON b.id=f.batch_id
UNION ALL
SELECT 'capture_file',c.tenant_id,c.id,to_jsonb(c)
FROM pg_temp.capture_material_fixture f JOIN public.capture_file c ON c.id=f.file_id
UNION ALL
SELECT 'capture_page',p.tenant_id,p.id,to_jsonb(p)
FROM pg_temp.capture_material_fixture f JOIN public.capture_page p ON p.id=f.capture_page_id
UNION ALL
SELECT 'capture_operation',o.tenant_id,o.id,to_jsonb(o)
FROM pg_temp.capture_material_fixture f JOIN public.capture_operation o ON o.id=f.operation_id;
