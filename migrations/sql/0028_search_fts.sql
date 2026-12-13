BEGIN;

-- Running upgrade 0027_runtime_installs -> 0028_search_fts

-- 全文检索从「每次查询现算 to_tsvector」改为「生成列 + GIN」。
--
-- 旧实现每次搜索都对 messages.content / media_assets.name 全表调用
-- to_tsvector 再比较，行数一过十万就是秒级延迟，且无法命中任何索引。
-- 生成列把分词固定在写入时，GIN 索引让 @@ 直接走索引。
--
-- **必须用带 regconfig 的两参数形式**：to_tsvector(text) 不是 immutable，
-- 不能出现在生成列表达式里；to_tsvector('simple', text) 是 immutable。
-- 配置保持 'simple'，与 search_handler 原有查询一致（不引额外词典依赖）。

ALTER TABLE messages
    ADD COLUMN IF NOT EXISTS content_tsv tsvector
    GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, coalesce(content, ''))) STORED;

CREATE INDEX IF NOT EXISTS ix_messages_content_tsv
    ON messages USING GIN (content_tsv);

ALTER TABLE media_assets
    ADD COLUMN IF NOT EXISTS name_tsv tsvector
    GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, coalesce(name, ''))) STORED;

CREATE INDEX IF NOT EXISTS ix_media_assets_name_tsv
    ON media_assets USING GIN (name_tsv);

UPDATE alembic_version SET version_num='0028_search_fts' WHERE alembic_version.version_num = '0027_runtime_installs';

COMMIT;
