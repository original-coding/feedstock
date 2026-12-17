-- feedstock center v1 初始 schema。
-- 约定：所有时间列为 timestamptz（UTC 存储）；主键 UUID 由应用生成。
-- 本迁移可重复执行（IF NOT EXISTS），并由 schema_migrations 控制只记录一次。

CREATE EXTENSION IF NOT EXISTS vector;

-- ---------------------------------------------------------------------------
-- 账户、会话、OAuth、PAT
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS users (
    user_id                  uuid PRIMARY KEY,
    username                 text NOT NULL UNIQUE,
    display_name             text NOT NULL,
    password_hash            text NOT NULL,
    is_admin                 boolean NOT NULL DEFAULT false,
    enabled                  boolean NOT NULL DEFAULT true,
    password_change_required boolean NOT NULL DEFAULT true,
    created_at               timestamptz NOT NULL,
    updated_at               timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS login_sessions (
    session_id  uuid PRIMARY KEY,
    token_hash  text NOT NULL UNIQUE,
    user_id     uuid NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL,
    expires_at  timestamptz NOT NULL,
    revoked_at  timestamptz
);
CREATE INDEX IF NOT EXISTS login_sessions_user_idx ON login_sessions (user_id);

CREATE TABLE IF NOT EXISTS oauth_codes (
    code_id               uuid PRIMARY KEY,
    code_hash             text NOT NULL UNIQUE,
    user_id               uuid NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    client_id             text NOT NULL,
    redirect_uri          text NOT NULL,
    code_challenge        text NOT NULL,
    code_challenge_method text NOT NULL,
    created_at            timestamptz NOT NULL,
    expires_at            timestamptz NOT NULL,
    used_at               timestamptz
);

CREATE TABLE IF NOT EXISTS oauth_refresh_tokens (
    refresh_id       uuid PRIMARY KEY,
    token_hash       text NOT NULL UNIQUE,
    user_id          uuid NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    client_id        text NOT NULL,
    family_id        uuid NOT NULL,
    parent_hash      text,
    replaced_by_hash text,
    created_at       timestamptz NOT NULL,
    expires_at       timestamptz NOT NULL,
    revoked_at       timestamptz
);
CREATE INDEX IF NOT EXISTS oauth_refresh_tokens_user_idx ON oauth_refresh_tokens (user_id);
CREATE INDEX IF NOT EXISTS oauth_refresh_tokens_family_idx ON oauth_refresh_tokens (family_id);

CREATE TABLE IF NOT EXISTS pats (
    pat_id       uuid PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    name         text NOT NULL,
    token_hash   text NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL,
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz,
    last_used_at timestamptz
);
CREATE INDEX IF NOT EXISTS pats_user_idx ON pats (user_id);

-- ---------------------------------------------------------------------------
-- 用户组
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS groups (
    group_id   uuid PRIMARY KEY,
    name       text NOT NULL,
    owner_id   uuid NOT NULL REFERENCES users(user_id),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS groups_owner_idx ON groups (owner_id);

CREATE TABLE IF NOT EXISTS group_members (
    group_id uuid NOT NULL REFERENCES groups(group_id) ON DELETE CASCADE,
    user_id  uuid NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    added_at timestamptz NOT NULL,
    PRIMARY KEY (group_id, user_id)
);
CREATE INDEX IF NOT EXISTS group_members_user_idx ON group_members (user_id);

-- ---------------------------------------------------------------------------
-- 连接器、项目、文件、版本、向量
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS connectors (
    connector_id          uuid PRIMARY KEY,
    owner_id              uuid NOT NULL REFERENCES users(user_id),
    credential_hash       text UNIQUE,
    credential_created_at timestamptz,
    last_seen_at          timestamptz,
    fetch_url             text,
    software_version      text,
    disk_capacity_bytes   bigint,
    disk_used_bytes       bigint,
    created_at            timestamptz NOT NULL,
    updated_at            timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS connectors_owner_idx ON connectors (owner_id);

CREATE TABLE IF NOT EXISTS projects (
    project_id                uuid PRIMARY KEY,
    connector_id              uuid NOT NULL REFERENCES connectors(connector_id),
    project_name              text NOT NULL,
    owner_id                  uuid NOT NULL REFERENCES users(user_id),
    summary                   text NOT NULL,
    tags                      text[] NOT NULL DEFAULT '{}',
    project_max_classification text NOT NULL CHECK (project_max_classification IN ('L1', 'L2')),
    discoverability           text NOT NULL DEFAULT 'public' CHECK (discoverability IN ('public', 'restricted', 'hidden')),
    current_snapshot_hash     text,
    created_at                timestamptz NOT NULL,
    updated_at                timestamptz NOT NULL,
    UNIQUE (connector_id, project_name)
);
CREATE INDEX IF NOT EXISTS projects_owner_idx ON projects (owner_id);

CREATE TABLE IF NOT EXISTS files (
    file_id         uuid PRIMARY KEY,
    project_id      uuid NOT NULL REFERENCES projects(project_id) ON DELETE CASCADE,
    path            text NOT NULL,
    summary         text NOT NULL,
    classification  text NOT NULL CHECK (classification IN ('L1', 'L2')),
    discoverability text NOT NULL DEFAULT 'public' CHECK (discoverability IN ('public', 'restricted', 'hidden')),
    content_hash    text NOT NULL,
    present         boolean NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL,
    UNIQUE (project_id, path)
);
CREATE INDEX IF NOT EXISTS files_project_idx ON files (project_id);
CREATE INDEX IF NOT EXISTS files_project_present_idx ON files (project_id, present);

CREATE TABLE IF NOT EXISTS file_versions (
    version_id   uuid PRIMARY KEY,
    file_id      uuid NOT NULL REFERENCES files(file_id) ON DELETE CASCADE,
    content_hash text NOT NULL,
    summary      text NOT NULL,
    created_at   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS file_versions_file_idx ON file_versions (file_id, created_at);

-- 向量列不限定维度；维度随行记录，检索时只比较相同 model_id + model_version 的行。
CREATE TABLE IF NOT EXISTS project_embeddings (
    project_id    uuid NOT NULL REFERENCES projects(project_id) ON DELETE CASCADE,
    model_id      text NOT NULL,
    model_version text NOT NULL,
    dimension     integer NOT NULL,
    embedding     vector NOT NULL,
    updated_at    timestamptz NOT NULL,
    PRIMARY KEY (project_id, model_id, model_version)
);

CREATE TABLE IF NOT EXISTS file_embeddings (
    file_id       uuid NOT NULL REFERENCES files(file_id) ON DELETE CASCADE,
    model_id      text NOT NULL,
    model_version text NOT NULL,
    dimension     integer NOT NULL,
    embedding     vector NOT NULL,
    updated_at    timestamptz NOT NULL,
    PRIMARY KEY (file_id, model_id, model_version)
);

-- 元数据向量：项目元数据文本 = 名称 + 排序标签；文件元数据文本 = 路径。
-- 摘要向量（project_embeddings/file_embeddings）只由摘要原文生成。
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

-- ---------------------------------------------------------------------------
-- 授权与审批
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS grants (
    grant_id           uuid PRIMARY KEY,
    subject_type       text NOT NULL CHECK (subject_type IN ('user', 'group')),
    subject_id         uuid NOT NULL,
    action             text NOT NULL CHECK (action IN ('view', 'fetch_raw', 'manage_grants')),
    state              text NOT NULL CHECK (state IN ('pending', 'active', 'rejected', 'revoked', 'expired')),
    purpose            text NOT NULL,
    created_by         uuid NOT NULL REFERENCES users(user_id),
    requested_days     integer NOT NULL DEFAULT 90,
    pending_expires_at timestamptz,
    expires_at         timestamptz,
    decided_at         timestamptz,
    decided_by         uuid REFERENCES users(user_id),
    created_at         timestamptz NOT NULL,
    updated_at         timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS grants_subject_idx ON grants (subject_type, subject_id);
CREATE INDEX IF NOT EXISTS grants_state_idx ON grants (state);
CREATE INDEX IF NOT EXISTS grants_created_by_idx ON grants (created_by);
CREATE INDEX IF NOT EXISTS grants_decided_by_idx ON grants (decided_by);

CREATE TABLE IF NOT EXISTS grant_resources (
    grant_id        uuid NOT NULL REFERENCES grants(grant_id) ON DELETE CASCADE,
    resource_type   text NOT NULL CHECK (resource_type IN ('project', 'file')),
    resource_id     uuid NOT NULL,
    project_id      uuid NOT NULL REFERENCES projects(project_id),
    file_id         uuid REFERENCES files(file_id),
    classification  text NOT NULL CHECK (classification IN ('L1', 'L2')),
    ordinal         integer NOT NULL DEFAULT 0,
    PRIMARY KEY (grant_id, resource_type, resource_id)
);
CREATE INDEX IF NOT EXISTS grant_resources_resource_idx ON grant_resources (resource_type, resource_id);
CREATE INDEX IF NOT EXISTS grant_resources_project_idx ON grant_resources (project_id);
CREATE INDEX IF NOT EXISTS grant_resources_file_idx ON grant_resources (file_id);

-- ---------------------------------------------------------------------------
-- 取数 ticket
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS tickets (
    ticket_id            uuid PRIMARY KEY,
    ticket_hash          text NOT NULL UNIQUE,
    user_id              uuid NOT NULL REFERENCES users(user_id),
    connector_id         uuid NOT NULL REFERENCES connectors(connector_id),
    file_id              uuid NOT NULL REFERENCES files(file_id),
    file_hash            text NOT NULL,
    action               text NOT NULL DEFAULT 'fetch_raw',
    created_at           timestamptz NOT NULL,
    expires_at           timestamptz NOT NULL,
    used_at              timestamptz,
    used_by_connector_id uuid REFERENCES connectors(connector_id)
);
CREATE INDEX IF NOT EXISTS tickets_user_idx ON tickets (user_id);
CREATE INDEX IF NOT EXISTS tickets_file_idx ON tickets (file_id);

-- ---------------------------------------------------------------------------
-- 审计（仅追加；应用层不提供更新/删除）
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS audit_events (
    event_id      uuid PRIMARY KEY,
    occurred_at   timestamptz NOT NULL,
    actor_type    text NOT NULL CHECK (actor_type IN ('user', 'connector', 'system')),
    actor_id      text NOT NULL,
    action        text NOT NULL,
    resource_type text NOT NULL,
    resource_id   text,
    connector_id  uuid,
    project_id    uuid,
    path          text,
    decision      text NOT NULL CHECK (decision IN ('allow', 'deny', 'pending', 'recorded', 'expired')),
    reason        text NOT NULL DEFAULT '',
    request_id    text NOT NULL,
    network_ip    text,
    network_port  integer
);
CREATE INDEX IF NOT EXISTS audit_events_occurred_idx ON audit_events (occurred_at DESC, event_id DESC);
CREATE INDEX IF NOT EXISTS audit_events_actor_idx ON audit_events (actor_type, actor_id);
CREATE INDEX IF NOT EXISTS audit_events_project_idx ON audit_events (project_id);
CREATE INDEX IF NOT EXISTS audit_events_action_idx ON audit_events (action);
CREATE INDEX IF NOT EXISTS audit_events_resource_idx ON audit_events (resource_type, resource_id);
