-- 恢复库可复用旧的世代值，但事务号历史已变化。库所有者在同一事务轮换世代并清空标记。
DO $restore_grant_cache$
DECLARE
  latest_version TEXT;
  migration_applied BOOLEAN;
  journal REGCLASS := pg_catalog.to_regclass('public.auth_grant_journal');
  epoch REGCLASS := pg_catalog.to_regclass('public.auth_grant_epoch');
  change_function REGPROCEDURE := pg_catalog.to_regprocedure('public.auth_record_grant_change()');
  metadata_function REGPROCEDURE := pg_catalog.to_regprocedure(
    'public.auth_grant_cache_metadata(text,uuid,uuid,uuid,text,timestamptz)');
  new_generation UUID;
  applied_generation UUID;
BEGIN
  SELECT max(left(filename, 6)), count(*) FILTER (
    WHERE filename = '000261_auth_grant_cache_journal.sql') = 1
  INTO latest_version, migration_applied
  FROM public.schema_migration;

  -- 旧备份可以没有授权旁表。账本和对象必须一致，避免原库中残留的新版本对象被误用。
  IF latest_version < '000261' AND NOT migration_applied
    AND journal IS NULL AND epoch IS NULL AND change_function IS NULL AND metadata_function IS NULL THEN
    RETURN;
  END IF;
  IF NOT migration_applied OR journal IS NULL OR epoch IS NULL
    OR change_function IS NULL OR metadata_function IS NULL THEN
    RAISE EXCEPTION 'restored authorization grant cache schema does not match migration 000261';
  END IF;

  -- tgtype 的 29 表示逐行 INSERT/UPDATE/DELETE，32 表示逐语句 TRUNCATE；两者都必须在动作之后调用。
  IF EXISTS (
    SELECT 1
    FROM (VALUES ('permission'), ('role'), ('role_permission'), ('user_role')) AS sources(table_name)
    CROSS JOIN (VALUES ('zz_auth_grant_change', 29), ('zz_auth_grant_truncate', 32)) AS expected(name, event_type)
    WHERE NOT EXISTS (
      SELECT 1
      FROM pg_catalog.pg_trigger AS installed
      WHERE installed.tgrelid = pg_catalog.to_regclass('public.' || sources.table_name)
        AND installed.tgname = expected.name AND installed.tgfoid = change_function
        AND installed.tgtype = expected.event_type AND installed.tgenabled IN ('O', 'A')
        AND NOT installed.tgisinternal
    )
  ) THEN
    RAISE EXCEPTION 'restored authorization change triggers are missing or disabled';
  END IF;

  -- 与日常清理使用相同锁顺序。任一操作失败时，旧世代和旧标记一起保留。
  new_generation := pg_catalog.gen_random_uuid();
  UPDATE public.auth_grant_epoch SET generation = new_generation
  WHERE singleton AND generation IS DISTINCT FROM new_generation
  RETURNING generation INTO applied_generation;
  IF applied_generation IS DISTINCT FROM new_generation THEN
    RAISE EXCEPTION 'restored authorization grant cache epoch did not rotate';
  END IF;
  TRUNCATE TABLE public.auth_grant_journal;
END;
$restore_grant_cache$;
