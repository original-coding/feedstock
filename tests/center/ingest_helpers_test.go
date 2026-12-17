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

// 本文件提供 集成测试共用的快照构造与 HTTP 辅助（不修改 harness）。

const catalogConnectorHeader = "X-Feedstock-Connector-Token"

// catalogHash 返回 seed 的 SHA-256 小写十六进制（用于构造内容 hash 与快照 hash）。
func catalogHash(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

// catalogFile 构造一个合法快照文件项（content_hash 由 path 派生）。
func catalogFile(path, summary, classification string) map[string]any {
	return map[string]any{
		"path":           path,
		"content_hash":   catalogHash("content:" + path),
		"summary":        summary,
		"classification": classification,
	}
}

// catalogFileWithHash 构造指定内容 hash 的快照文件项。
func catalogFileWithHash(path, summary, classification, contentHash string) map[string]any {
	return map[string]any{
		"path":           path,
		"content_hash":   contentHash,
		"summary":        summary,
		"classification": classification,
	}
}

// catalogSnapshotHash 用 canonical 包计算给定项目/文件的快照 hash（与中心校验一致）。
func catalogSnapshotHash(t *testing.T, name, summary string, tags []string, files []map[string]any) string {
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

// catalogManifest 构造一个合法 SnapshotManifest（schema_version=1、sha256-jcs-v1、hash 正确）。
func catalogManifest(t *testing.T, name, summary string, tags []string, files []map[string]any) map[string]any {
	t.Helper()
	if tags == nil {
		tags = []string{}
	}
	return map[string]any{
		"schema_version":          "1",
		"snapshot_hash_algorithm": canonical.Algorithm,
		"snapshot_hash":           catalogSnapshotHash(t, name, summary, tags, files),
		"project": map[string]any{
			"name":    name,
			"summary": summary,
			"tags":    tags,
		},
		"files": files,
	}
}

// catalogPostIngest 发送带连接器凭据的接入请求（用户身份来自 c.Token）。
func catalogPostIngest(c *Client, credential string, body any) *Result {
	return c.PostJSONHeaders("/api/v1/connector/ingest", body, map[string]string{catalogConnectorHeader: credential})
}

// catalogPostIngestRaw 发送原始请求体（用于畸形 JSON / 非对象根等用例）。
func catalogPostIngestRaw(c *Client, credential, raw string) *Result {
	return c.Do("POST", "/api/v1/connector/ingest", strings.NewReader(raw), map[string]string{
		"Content-Type":         "application/json",
		catalogConnectorHeader: credential,
	})
}

// catalogProjectRow 是接入/目录/检索测试使用的项目行快照。
type catalogProjectRow struct {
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

// catalogProjectByKey 按 (connector_id, project_name) 读取项目；不存在返回 nil。
func (h *Harness) catalogProjectByKey(connectorID uuid.UUID, name string) *catalogProjectRow {
	h.T.Helper()
	var row catalogProjectRow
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

// catalogFileRow 是测试使用的文件行快照。
type catalogFileRow struct {
	FileID          uuid.UUID
	Summary         string
	Classification  string
	Discoverability string
	ContentHash     string
	Present         bool
	UpdatedAt       time.Time
}

// catalogFileByPath 按 (project_id, path) 读取文件；不存在返回 nil。
func (h *Harness) catalogFileByPath(projectID uuid.UUID, path string) *catalogFileRow {
	h.T.Helper()
	var row catalogFileRow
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

// catalogCount 执行 SELECT count(*) 查询。
func (h *Harness) catalogCount(query string, args ...any) int {
	h.T.Helper()
	var n int
	if err := h.Pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		h.T.Fatalf("count query failed: %v", err)
	}
	return n
}

// catalogIngestAudits 返回 ingest.submit 审计事件（按时间顺序）。
func (h *Harness) catalogIngestAudits() []ingestAuditRow {
	h.T.Helper()
	return h.catalogAudits("ingest.submit")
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

// catalogAudits 按 action 读取审计事件（含 resource 字段；按 occurred_at,event_id 升序）。
func (h *Harness) catalogAudits(action string) []ingestAuditRow {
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

// catalogMustIngest 期望接入成功并返回解析后的结果；失败则测试终止。
func catalogMustIngest(t *testing.T, c *Client, credential string, manifest map[string]any, wantStatus string) ingest.Result {
	t.Helper()
	res := catalogPostIngest(c, credential, manifest)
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

// catalogProblemFields 提取 problem.errors 的 field 列表。
func catalogProblemFields(t *testing.T, res *Result) []string {
	t.Helper()
	p := res.Problem(t)
	out := make([]string, 0, len(p.Errors))
	for _, e := range p.Errors {
		out = append(out, e.Field)
	}
	return out
}

// catalogHasField 判断字段列表是否包含指定字段。
func catalogHasField(fields []string, want string) bool {
	for _, f := range fields {
		if f == want {
			return true
		}
	}
	return false
}

// catalogHasAudit 判断审计事件列表中是否存在指定 decision/reason 的事件；resourceID 非空时还需匹配。
func catalogHasAudit(audits []ingestAuditRow, decision, reason, resourceID string) bool {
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

// catalogVectorLiteral 将向量格式化为 pgvector 文本字面量（供 SQL seed 嵌入使用）。
func catalogVectorLiteral(vec []float32) string {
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

// catalogSeedProjectEmbedding 直接写入项目向量（测试用；不经过接入端点）。
func (h *Harness) catalogSeedProjectEmbedding(projectID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO project_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (project_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		projectID, modelID, modelVersion, len(vec), catalogVectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed project embedding: %v", err)
	}
}

// catalogSeedFileEmbedding 直接写入文件向量（测试用）。
func (h *Harness) catalogSeedFileEmbedding(fileID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO file_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (file_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		fileID, modelID, modelVersion, len(vec), catalogVectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed file embedding: %v", err)
	}
}

// catalogSeedProjectMetaEmbedding 直接写入项目元数据向量（；测试用，不经过接入端点）。
func (h *Harness) catalogSeedProjectMetaEmbedding(projectID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO project_meta_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (project_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		projectID, modelID, modelVersion, len(vec), catalogVectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed project meta embedding: %v", err)
	}
}

// catalogSeedFileMetaEmbedding 直接写入文件元数据向量（；测试用）。
func (h *Harness) catalogSeedFileMetaEmbedding(fileID uuid.UUID, modelID, modelVersion string, vec []float32) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO file_meta_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)
ON CONFLICT (file_id, model_id, model_version) DO UPDATE SET dimension = EXCLUDED.dimension, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
		fileID, modelID, modelVersion, len(vec), catalogVectorLiteral(vec), h.Now()); err != nil {
		h.T.Fatalf("seed file meta embedding: %v", err)
	}
}

// catalogEmbeddingRow 是某 project/file 在单张嵌入表中的当前行快照（测试用）。
type catalogEmbeddingRow struct {
	Text         string
	UpdatedAt    time.Time
	ModelID      string
	ModelVersion string
	Dimension    int
}

// catalogEmbeddingBy 读取某嵌入表中指定 project/file 的当前行；不存在返回 nil。
func (h *Harness) catalogEmbeddingBy(query string, id uuid.UUID) *catalogEmbeddingRow {
	h.T.Helper()
	var row catalogEmbeddingRow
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

// catalogProjectEmbedding 读取项目摘要向量当前行；不存在返回 nil。
func (h *Harness) catalogProjectEmbedding(projectID uuid.UUID) *catalogEmbeddingRow {
	return h.catalogEmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM project_embeddings WHERE project_id = $1`, projectID)
}

// catalogProjectMetaEmbedding 读取项目元数据向量当前行；不存在返回 nil。
func (h *Harness) catalogProjectMetaEmbedding(projectID uuid.UUID) *catalogEmbeddingRow {
	return h.catalogEmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM project_meta_embeddings WHERE project_id = $1`, projectID)
}

// catalogFileEmbedding 读取文件摘要向量当前行；不存在返回 nil。
func (h *Harness) catalogFileEmbedding(fileID uuid.UUID) *catalogEmbeddingRow {
	return h.catalogEmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM file_embeddings WHERE file_id = $1`, fileID)
}

// catalogFileMetaEmbedding 读取文件元数据向量当前行；不存在返回 nil。
func (h *Harness) catalogFileMetaEmbedding(fileID uuid.UUID) *catalogEmbeddingRow {
	return h.catalogEmbeddingBy(`SELECT embedding::text, updated_at, model_id, model_version, dimension FROM file_meta_embeddings WHERE file_id = $1`, fileID)
}

// catalogAssertEmbeddingUnchanged 断言嵌入行在操作后与之前完全一致（含行存在性）。
func catalogAssertEmbeddingUnchanged(t *testing.T, label string, before, after *catalogEmbeddingRow) {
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

// catalogAssertKeys 断言 JSON 对象的键集合恰为 want（用于校验响应字段与 schema 一致、
// 无多余字段）。
func catalogAssertKeys(t *testing.T, raw []byte, want ...string) {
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
