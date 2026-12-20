-- 搜索只复制筛选和排序所需的列。回填和启用触发器同事务，写操作不能在两步之间遗漏。
LOCK TABLE public.question_bank_item, public.question_bank_item_version IN SHARE ROW EXCLUSIVE MODE;
SET LOCAL edugrade.tenant_id = 'maintenance';

-- 编码与题干独立做大小写折叠。编码不含控制字符，查询含分隔符时由网关回退到逐列比较。
CREATE VIEW public.question_bank_search_source AS
SELECT i.tenant_id, i.bank_id,
       (v.id IS NOT DISTINCT FROM i.current_published_version_id) AS published,
       CASE WHEN v.workflow_status = 'draft' THEN v.author_id END AS draft_author,
       (lower(i.item_code) || chr(1) || lower(coalesce(v.content->>'stem',''))) COLLATE "C" AS body,
       v.id, v.updated_at, v.created_at, i.item_code, v.version_no, i.id AS item_id
FROM public.question_bank_item i
JOIN public.question_bank_item_version v ON v.tenant_id = i.tenant_id AND v.item_id = i.id
WHERE i.status = 'active' AND i.kind = 'question';
REVOKE ALL ON public.question_bank_search_source FROM PUBLIC, edugrade_tenant_runtime;

CREATE TABLE public.question_bank_search_entry AS
SELECT * FROM public.question_bank_search_source ORDER BY tenant_id, bank_id, updated_at DESC, id;
ALTER TABLE public.question_bank_search_entry
  ADD PRIMARY KEY(tenant_id,id),
  ADD FOREIGN KEY(tenant_id,item_id,id) REFERENCES public.question_bank_item_version(tenant_id,item_id,id);
CREATE INDEX question_search_version_fk ON public.question_bank_search_entry(tenant_id,item_id,id);
CREATE INDEX question_search_updated ON public.question_bank_search_entry(tenant_id,bank_id,updated_at DESC,id);
CREATE INDEX question_search_created ON public.question_bank_search_entry(tenant_id,bank_id,created_at DESC,id);
CREATE INDEX question_search_code ON public.question_bank_search_entry(tenant_id,bank_id,item_code,item_id,version_no DESC,id);

ALTER TABLE public.question_bank_search_entry ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.question_bank_search_entry FORCE ROW LEVEL SECURITY;
-- 每条语句只解析一次租户。无范围或非规范值都不可读，维护范围沿用既有独立连接池。
CREATE POLICY edugrade_tenant_isolation ON public.question_bank_search_entry USING (
  (SELECT current_setting('edugrade.tenant_id',true) = 'maintenance')
  OR tenant_id = (SELECT CASE WHEN val COLLATE "C" ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
                              THEN val::uuid END
                  FROM (SELECT current_setting('edugrade.tenant_id',true) AS val) scope)
);
REVOKE ALL ON public.question_bank_search_entry FROM PUBLIC, edugrade_tenant_runtime;
GRANT SELECT ON public.question_bank_search_entry TO edugrade_tenant_runtime;

-- 运行角色不能改搜索表。仅由下列两个触发器按源行刷新。版本不可删除或更换所属题目。
-- 写版本时锁住父题，避免改编码、切换发布指针或退役与新增草稿交错导致旧值残留。
CREATE FUNCTION public.refresh_question_bank_search_entry() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $sync$
BEGIN
  IF TG_RELID = 'public.question_bank_item_version'::regclass THEN
    PERFORM 1 FROM public.question_bank_item WHERE tenant_id = NEW.tenant_id AND id = NEW.item_id FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'search item missing'; END IF;
    DELETE FROM public.question_bank_search_entry WHERE tenant_id = NEW.tenant_id AND id = NEW.id;
    INSERT INTO public.question_bank_search_entry
      SELECT * FROM public.question_bank_search_source WHERE tenant_id = NEW.tenant_id AND id = NEW.id;
  ELSIF TG_RELID = 'public.question_bank_item'::regclass THEN
    DELETE FROM public.question_bank_search_entry WHERE tenant_id = NEW.tenant_id AND item_id = NEW.id;
    INSERT INTO public.question_bank_search_entry
      SELECT * FROM public.question_bank_search_source WHERE tenant_id = NEW.tenant_id AND item_id = NEW.id;
  ELSE
    RAISE EXCEPTION 'unexpected search source';
  END IF;
  RETURN NEW;
END
$sync$;
REVOKE ALL ON FUNCTION public.refresh_question_bank_search_entry() FROM PUBLIC, edugrade_tenant_runtime;
CREATE TRIGGER question_bank_version_search AFTER INSERT OR UPDATE ON public.question_bank_item_version
  FOR EACH ROW EXECUTE FUNCTION public.refresh_question_bank_search_entry();
CREATE TRIGGER question_bank_item_search AFTER UPDATE OF item_code,bank_id,kind,status,current_published_version_id ON public.question_bank_item
  FOR EACH ROW WHEN ((NEW.item_code,NEW.bank_id,NEW.kind,NEW.status,NEW.current_published_version_id)
    IS DISTINCT FROM (OLD.item_code,OLD.bank_id,OLD.kind,OLD.status,OLD.current_published_version_id))
  EXECUTE FUNCTION public.refresh_question_bank_search_entry();
ANALYZE public.question_bank_search_entry;
