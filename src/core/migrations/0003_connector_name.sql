-- 连接器可选人读名称；NULL 表示未命名（旧连接器或创建时未提供名称）。
-- 名称不要求唯一；应用层校验去首尾空白后 1..128 字符且不含控制字符，这里补长度约束。
ALTER TABLE connectors ADD COLUMN IF NOT EXISTS name text;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'connectors_name_check'
    ) THEN
        ALTER TABLE connectors ADD CONSTRAINT connectors_name_check
            CHECK (name IS NULL OR char_length(name) BETWEEN 1 AND 128);
    END IF;
END $$;
