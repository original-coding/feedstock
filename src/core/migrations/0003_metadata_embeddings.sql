-- 元数据向量（T22 语义召回重构）：
-- 项目元数据文本 = 名称 + 标签；文件元数据文本 = 路径。
-- 摘要向量仍存于 project_embeddings / file_embeddings（只由摘要生成）。
CREATE TABLE IF NOT EXISTS project_meta_embeddings (
    project_id    uuid NOT NULL REFERENCES projects(project_id) ON DELETE CASCADE,
    model_id      text NOT NULL,
    model_version text NOT NULL,
    dimension     integer NOT NULL,
    embedding     vector NOT NULL,
    updated_at    timestamptz NOT NULL,
    PRIMARY KEY (project_id, model_id, model_version)
);

CREATE TABLE IF NOT EXISTS file_meta_embeddings (
    file_id       uuid NOT NULL REFERENCES files(file_id) ON DELETE CASCADE,
    model_id      text NOT NULL,
    model_version text NOT NULL,
    dimension     integer NOT NULL,
    embedding     vector NOT NULL,
    updated_at    timestamptz NOT NULL,
    PRIMARY KEY (file_id, model_id, model_version)
);
