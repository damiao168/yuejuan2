BEGIN;
LOCK TABLE public.file_asset IN ACCESS EXCLUSIVE MODE;
DO $remap$
DECLARE
  guards JSONB;
  guard RECORD;
  references_json JSONB := convert_from(decode('@VERIFIED_REFERENCES@','base64'),'UTF8')::jsonb;
BEGIN
  CREATE TEMP TABLE recovery_verified_files ON COMMIT DROP AS
  SELECT id,storage_bucket,storage_key,size_bytes,hash_sha256
  FROM jsonb_to_recordset(references_json) AS f(id UUID,storage_bucket TEXT,storage_key TEXT,size_bytes BIGINT,hash_sha256 TEXT);
  ALTER TABLE pg_temp.recovery_verified_files ADD PRIMARY KEY (id);
  IF EXISTS (
    SELECT 1 FROM pg_temp.recovery_verified_files v
    FULL JOIN (SELECT id,storage_bucket,storage_key,size_bytes,hash_sha256 FROM public.file_asset
      WHERE deleted_at IS NULL AND lifecycle_status IN ('active','orphan_recovered')) f USING (id)
    WHERE v.id IS NULL OR f.id IS NULL OR v.storage_bucket IS DISTINCT FROM '@SOURCE_BUCKET@'
      OR (f.storage_bucket,f.storage_key,f.size_bytes,f.hash_sha256) IS DISTINCT FROM
         (v.storage_bucket,v.storage_key,v.size_bytes,v.hash_sha256)
  ) THEN RAISE EXCEPTION 'restored file references differ from verified backup'; END IF;

  SELECT COALESCE(jsonb_object_agg(tgname,tgenabled),'{}'::jsonb) INTO guards FROM pg_trigger
  WHERE tgrelid='public.file_asset'::regclass AND NOT tgisinternal
    AND tgname IN ('question_bank_file_guard','answer_sheet_library_reference_pinned','trg_reference_material_object_pin');
  FOR guard IN SELECT key,value FROM jsonb_each_text(guards) WHERE value<>'D' LOOP
    EXECUTE format('ALTER TABLE public.file_asset DISABLE TRIGGER %I',guard.key);
  END LOOP;
  UPDATE public.file_asset SET storage_bucket='@TARGET_BUCKET@' WHERE id IN (SELECT id FROM pg_temp.recovery_verified_files);
  FOR guard IN SELECT key,value FROM jsonb_each_text(guards) LOOP
    CASE guard.value
      WHEN 'O' THEN EXECUTE format('ALTER TABLE public.file_asset ENABLE TRIGGER %I',guard.key);
      WHEN 'A' THEN EXECUTE format('ALTER TABLE public.file_asset ENABLE ALWAYS TRIGGER %I',guard.key);
      WHEN 'R' THEN EXECUTE format('ALTER TABLE public.file_asset ENABLE REPLICA TRIGGER %I',guard.key);
      ELSE NULL;
    END CASE;
  END LOOP;
  UPDATE public.file_asset SET storage_bucket='@TARGET_BUCKET@'
  WHERE storage_bucket='@SOURCE_BUCKET@' AND deleted_at IS NULL AND lifecycle_status <> 'deleted';
END;
$remap$;
COMMIT;
