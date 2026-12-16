package center

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/canonical"
	"github.com/original-coding/feedstock/src/core/ingest"
)

// 本文件提供 T05 集成测试共用的快照构造与 HTTP 辅助（不修改 T04 harness）。

const t05ConnectorHeader = "X-Feedstock-Connector-Token"

// t05Hash 返回 seed 的 SHA-256 小写十六进制（用于构造内容 hash 与快照 hash）。
func t05Hash(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

// t05File 构造一个合法快照文件项（content_hash 由 path 派生）。
func t05File(path, summary, classification string) map[string]any {
	return map[string]any{
		"path":           path,
		"content_hash":   t05Hash("content:" + path),
		"summary":        summary,
		"classification": classification,
	}
}

// t05FileWithHash 构造指定内容 hash 的快照文件项。
func t05FileWithHash(path, summary, classification, contentHash string) map[string]any {
	return map[string]any{
		"path":           path,
		"content_hash":   contentHash,
		"summary":        summary,
		"classification": classification,
	}
}

// t05SnapshotHash 用 canonical 包计算给定项目/文件的快照 hash（与中心校验一致）。
func t05SnapshotHash(t *testing.T, name, summary string, tags []string, files []map[string]any) string {
	t.Helper()
	p := canonical.Project{Name: name, Summary: summary, Tags: tags}
	cf := make([]canonical.File, 0, len(files))
	for _, f := range files {
		path, _ := f["path"].(string)
		contentHash, _ := f["content_hash"].(string)
		fileSummary, _ := f["summary"].(string)
		class, _ := f["classification"].(string)
		cf = append(cf, canonical.File{Path: path, ContentHash: contentHash, Summary: fileSummary, Classification: class})
	}
	_, hash, err := canonical.CanonicalSnapshotHash(p, cf)
	if err != nil {
		t.Fatalf("compute snapshot hash: %v", err)
	}
	return hash
}

// t05Manifest 构造一个合法 SnapshotManifest（schema_version=1、sha256-jcs-v1、hash 正确）。
func t05Manifest(t *testing.T, name, summary string, tags []string, files []map[string]any) map[string]any {
	t.Helper()
	if tags == nil {
		tags = []string{}
	}
	return map[string]any{
		"schema_version":          "1",
		"snapshot_hash_algorithm": canonical.Algorithm,
		"snapshot_hash":           t05SnapshotHash(t, name, summary, tags, files),
		"project": map[string]any{
			"name":    name,
			"summary": summary,
			"tags":    tags,
		},
		"files": files,
	}
}

// t05PostIngest 发送带连接器凭据的接入请求（用户身份来自 c.Token）。
func t05PostIngest(c *Client, credential string, body any) *Result {
	return c.PostJSONHeaders("/api/v1/connector/ingest", body, map[string]string{t05ConnectorHeader: credential})
}

// t05PostIngestRaw 发送原始请求体（用于畸形 JSON / 非对象根等用例）。
func t05PostIngestRaw(c *Client, credential, raw string) *Result {
	return c.Do("POST", "/api/v1/connector/ingest", strings.NewReader(raw), map[string]string{
		"Content-Type":     "application/json",
		t05ConnectorHeader: credential,
	})
}

// t05ProjectRow 是接入/目录/检索测试使用的项目行快照。
type t05ProjectRow struct {
	ProjectID                uuid.UUID
	OwnerID                  uuid.UUID
	Summary                  string
	Tags                     []string
	ProjectMaxClassification string
	Discoverability          string
	CurrentSnapshotHash      *string
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

// t05ProjectByKey 按 (connector_id, project_name) 读取项目；不存在返回 nil。
func (h *Harness) t05ProjectByKey(connectorID uuid.UUID, name string) *t05ProjectRow {
	h.T.Helper()
	var row t05ProjectRow
	err := h.Pool.QueryRow(context.Background(), `
SELECT project_id, owner_id, summary, tags, project_max_classification, discoverability, current_snapshot_hash, created_at, updated_at
FROM projects WHERE connector_id = $1 AND project_name = $2`, connectorID, name).
		Scan(&row.ProjectID, &row.OwnerID, &row.Summary, &row.Tags, &row.ProjectMaxClassification,
			&row.Discoverability, &row.CurrentSnapshotHash, &row.CreatedAt, &row.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return nil
		}
		h.T.Fatalf("query project by key: %v", err)
	}
	row.CreatedAt = row.CreatedAt.UTC()
	row.UpdatedAt = row.UpdatedAt.UTC()
	return &row
}

// t05FileRow 是测试使用的文件行快照。
type t05FileRow struct {
	FileID          uuid.UUID
	Summary         string
	Classification  string
	Discoverability string
	ContentHash     string
	Present         bool
	UpdatedAt       time.Time
}

// t05FileByPath 按 (project_id, path) 读取文件；不存在返回 nil。
func (h *Harness) t05FileByPath(projectID uuid.UUID, path string) *t05FileRow {
	h.T.Helper()
	var row t05FileRow
	err := h.Pool.QueryRow(context.Background(), `
SELECT file_id, summary, classification, discoverability, content_hash, present, updated_at
FROM files WHERE project_id = $1 AND path = $2`, projectID, path).
		Scan(&row.FileID, &row.Summary, &row.Classification, &row.Discoverability, &row.ContentHash, &row.Present, &row.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return nil
		}
		h.T.Fatalf("query file by path: %v", err)
	}
	row.UpdatedAt = row.UpdatedAt.UTC()
	return &row
}

// t05Count 执行 SELECT count(*) 查询。
func (h *Harness) t05Count(query string, args ...any) int {
	h.T.Helper()
	var n int
	if err := h.Pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		h.T.Fatalf("count query failed: %v", err)
	}
	return n
}

// t05IngestAudits 返回 ingest.submit 审计事件（按时间顺序）。
func (h *Harness) t05IngestAudits() []ingestAuditRow {
	h.T.Helper()
	return h.t05Audits("ingest.submit")
}

type ingestAuditRow struct {
	ActorType    string
	ActorID      string
	Decision     string
	Reason       string
	ResourceType string
	ResourceID   string
	ConnectorID  string
	ProjectID    string
	RequestID    string
}

// t05Audits 按 action 读取审计事件（含 resource 字段；按 occurred_at,event_id 升序）。
func (h *Harness) t05Audits(action string) []ingestAuditRow {
	h.T.Helper()
	rows, err := h.Pool.Query(context.Background(), `
SELECT actor_type, actor_id, decision, reason, resource_type, COALESCE(resource_id, ''), COALESCE(connector_id::text, ''),
       COALESCE(project_id::text, ''), request_id
FROM audit_events WHERE action = $1 ORDER BY occurred_at ASC, event_id ASC`, action)
	if err != nil {
		h.T.Fatalf("query audits: %v", err)
	}
	defer rows.Close()
	out := []ingestAuditRow{}
	for rows.Next() {
		var ev ingestAuditRow
		if err := rows.Scan(&ev.ActorType, &ev.ActorID, &ev.Decision, &ev.Reason, &ev.ResourceType, &ev.ResourceID,
			&ev.ConnectorID, &ev.ProjectID, &ev.RequestID); err != nil {
			h.T.Fatalf("scan audit: %v", err)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		h.T.Fatalf("iterate audits: %v", err)
	}
	return out
}

// t05MustIngest 期望接入成功并返回解析后的结果；失败则测试终止。
func t05MustIngest(t *testing.T, c *Client, credential string, manifest map[string]any, wantStatus string) ingest.Result {
	t.Helper()
	res := t05PostIngest(c, credential, manifest)
	res.ExpectStatus(t, 200)
	var out ingest.Result
	res.Decode(t, &out)
	if out.SchemaVersion != "1" {
		t.Fatalf("ingest schema_version=%q want 1", out.SchemaVersion)
	}
	if out.Status != wantStatus {
		t.Fatalf("ingest status=%q want %q", out.Status, wantStatus)
	}
	if out.ProjectID == uuid.Nil || len(out.SnapshotHash) != 64 {
		t.Fatalf("invalid ingest result: %+v", out)
	}
	return out
}

// t05ProblemFields 提取 problem.errors 的 field 列表。
func t05ProblemFields(t *testing.T, res *Result) []string {
	t.Helper()
	p := res.Problem(t)
	out := make([]string, 0, len(p.Errors))
	for _, e := range p.Errors {
		out = append(out, e.Field)
	}
	return out
}

// t05HasField 判断字段列表是否包含指定字段。
func t05HasField(fields []string, want string) bool {
	for _, f := range fields {
		if f == want {
			return true
		}
	}
	return false
}

// t05HasAudit 判断审计事件列表中是否存在指定 decision/reason 的事件；resourceID 非空时还需匹配。
func t05HasAudit(audits []ingestAuditRow, decision, reason, resourceID string) bool {
	for _, a := range audits {
		if a.Decision != decision || a.Reason != reason {
			continue
		}
		if resourceID != "" && a.ResourceID != resourceID {
			continue
		}
		return true
	}
	return false
}

// t05VectorLiteral 将向量格式化为 pgvector 文本字面量（供 SQL seed 嵌入使用）。
func t05VectorLiteral(vec []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, v := range vec {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(v), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// t05SeedProjectEmbedding 直接写入项目向量（测试用；不经过接入端点）。
func (h *Harness) t05SeedProjectEmbedding(projectID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO project_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (project_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		projectID, modelID, modelVersion, len(vec), t05VectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed project embedding: %v", err)
	}
}

// t05SeedFileEmbedding 直接写入文件向量（测试用）。
func (h *Harness) t05SeedFileEmbedding(fileID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO file_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (file_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		fileID, modelID, modelVersion, len(vec), t05VectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed file embedding: %v", err)
	}
}

// t05SeedProjectMetaEmbedding 直接写入项目元数据向量（T22；测试用，不经过接入端点）。
func (h *Harness) t05SeedProjectMetaEmbedding(projectID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO project_meta_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (project_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		projectID, modelID, modelVersion, len(vec), t05VectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed project meta embedding: %v", err)
	}
}

// t05SeedFileMetaEmbedding 直接写入文件元数据向量（T22；测试用）。
func (h *Harness) t05SeedFileMetaEmbedding(fileID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO file_meta_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (file_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		fileID, modelID, modelVersion, len(vec), t05VectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed file meta embedding: %v", err)
	}
}

// t05EmbeddingRow 是某 project/file 在单张嵌入表中的当前行快照（T22 测试用）。
type t05EmbeddingRow struct {
	Text         string
	UpdatedAt    time.Time
	ModelID      string
	ModelVersion string
	Dimension    int
}

// t05EmbeddingBy 读取某嵌入表中指定 project/file 的当前行；不存在返回 nil。
func (h *Harness) t05EmbeddingBy(query string, id uuid.UUID) *t05EmbeddingRow {
	h.T.Helper()
	var row t05EmbeddingRow
	err := h.Pool.QueryRow(context.Background(), query, id).
		Scan(&row.Text, &row.UpdatedAt, &row.ModelID, &row.ModelVersion, &row.Dimension)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return nil
		}
		h.T.Fatalf("read embedding: %v", err)
	}
	row.UpdatedAt = row.UpdatedAt.UTC()
	return &row
}

// t05ProjectEmbedding 读取项目摘要向量当前行；不存在返回 nil。
func (h *Harness) t05ProjectEmbedding(projectID uuid.UUID) *t05EmbeddingRow {
	return h.t05EmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM project_embeddings WHERE project_id = $1`, projectID)
}

// t05ProjectMetaEmbedding 读取项目元数据向量当前行；不存在返回 nil。
func (h *Harness) t05ProjectMetaEmbedding(projectID uuid.UUID) *t05EmbeddingRow {
	return h.t05EmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM project_meta_embeddings WHERE project_id = $1`, projectID)
}

// t05FileEmbedding 读取文件摘要向量当前行；不存在返回 nil。
func (h *Harness) t05FileEmbedding(fileID uuid.UUID) *t05EmbeddingRow {
	return h.t05EmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM file_embeddings WHERE file_id = $1`, fileID)
}

// t05FileMetaEmbedding 读取文件元数据向量当前行；不存在返回 nil。
func (h *Harness) t05FileMetaEmbedding(fileID uuid.UUID) *t05EmbeddingRow {
	return h.t05EmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM file_meta_embeddings WHERE file_id = $1`, fileID)
}

// t05AssertEmbeddingUnchanged 断言嵌入行在操作后与之前完全一致（含行存在性）。
func t05AssertEmbeddingUnchanged(t *testing.T, label string, before, after *t05EmbeddingRow) {
	t.Helper()
	if before == nil || after == nil {
		if (before == nil) != (after == nil) {
			t.Errorf("%s embedding existence changed: before=%+v after=%+v", label, before, after)
		}
		return
	}
	if before.Text != after.Text || before.ModelID != after.ModelID || before.ModelVersion != after.ModelVersion ||
		before.Dimension != after.Dimension || !before.UpdatedAt.Equal(after.UpdatedAt) {
		t.Errorf("%s embedding changed: before=%+v after=%+v", label, before, after)
	}
}

// t05AssertKeys 断言 JSON 对象的键集合恰为 want（用于校验响应字段与 schema 一致、
// 无多余字段）。
func t05AssertKeys(t *testing.T, raw []byte, want ...string) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode JSON object: %v\nbody=%s", err, raw)
	}
	got := make([]string, 0, len(m))
	for k := range m {
		got = append(got, k)
	}
	sort.Strings(got)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(got, ",") != strings.Join(wantSorted, ",") {
		t.Errorf("JSON keys=%v want %v", got, wantSorted)
	}
}
