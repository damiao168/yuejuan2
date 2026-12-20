-- 000260 已有账号和授权在升级前提交，000261 无需回填授权数据。
INSERT INTO public.tenant (id, tenant_id, name, code, status)
VALUES ('03100000-0000-4000-8000-000000000011', '03100000-0000-4000-8000-000000000011', 'Grant ledger tenant', 'grant-ledger', 'active');

INSERT INTO public.app_user (id, tenant_id, username, display_name, password_hash, status)
VALUES ('03100000-0000-4000-8000-000000000021', '03100000-0000-4000-8000-000000000011', 'grant-ledger-user', 'Grant ledger user', 'fixture-only', 'active');

INSERT INTO public.role (id, tenant_id, code, name, scope_type)
VALUES ('03100000-0000-4000-8000-000000000031', '03100000-0000-4000-8000-000000000011', 'grant_ledger_role', 'Grant ledger role', 'school');

INSERT INTO public.permission (id, tenant_id, code, name, resource, action) VALUES
  ('03100000-0000-4000-8000-000000000041', '03100000-0000-4000-8000-000000000011', 'exam:grant-ledger-left', 'Left grant', 'exam', 'read'),
  ('03100000-0000-4000-8000-000000000042', '03100000-0000-4000-8000-000000000011', 'exam:grant-ledger-right', 'Right grant', 'exam', 'read');

INSERT INTO public.user_role (tenant_id, user_id, role_id, data_scope)
VALUES ('03100000-0000-4000-8000-000000000011', '03100000-0000-4000-8000-000000000021', '03100000-0000-4000-8000-000000000031', '{"scope":"school"}');

INSERT INTO public.role_permission (tenant_id, role_id, permission_id) VALUES
  ('03100000-0000-4000-8000-000000000011', '03100000-0000-4000-8000-000000000031', '03100000-0000-4000-8000-000000000041'),
  ('03100000-0000-4000-8000-000000000011', '03100000-0000-4000-8000-000000000031', '03100000-0000-4000-8000-000000000042');

INSERT INTO public.auth_session (tenant_id, user_id, token_hash, device_id, expires_at)
VALUES ('03100000-0000-4000-8000-000000000011', '03100000-0000-4000-8000-000000000021', 'grant-ledger-session', 'grant-ledger-device', now() + interval '1 hour');
