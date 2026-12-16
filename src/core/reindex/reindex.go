// Package reindex 提供中心向量一次性重建（T22）。
//
// 何时需要：向量化文本方案或 embedding 模型/版本变化时（例如 T22 从“名称+标签+摘要”单向量
// 切换为摘要向量 + 元数据向量）。数据未更新且方案未变时无需运行；摘要/标签变更由 ingest/patch
// 按字段增量重嵌入。本命令按当前库内摘要/标签/路径重算四类向量（幂等，可重复执行）。
package reindex

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/embedclient"
	"github.com/original-coding/feedstock/src/core/model"
)

// Result 汇总重建结果（不含摘要/路径等内容）。
type Result struct {
	Projects int
	Files    int
}

// Run 重建所有项目与 present 文件的摘要向量与元数据向量。按项目事务提交；失败返回错误，
// 已提交项目幂等，可重跑。移除文件（present=false）保留旧向量，不在本次重建范围。
func Run(ctx context.Context, pool *pgxpool.Pool, embedder app.Embedder, logger *slog.Logger) (Result, error) {
	if logger == nil {
		logger = slog.Default()
	}
	rows, err := pool.Query(ctx, `
SELECT p.project_id, p.project_name, p.summary, p.tags
FROM projects p ORDER BY p.updated_at DESC, p.project_id ASC`)
	if err != nil {
		return Result{}, fmt.Errorf("load projects: %w", err)
	}
	type projectRow struct {
		id      uuid.UUID
		name    string
		summary string
		tags    []string
	}
	projects := []projectRow{}
	for rows.Next() {
		var p projectRow
		if err := rows.Scan(&p.id, &p.name, &p.summary, &p.tags); err != nil {
			rows.Close()
			return Result{}, fmt.Errorf("scan project: %w", err)
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Result{}, fmt.Errorf("iterate projects: %w", err)
	}
	rows.Close()

	type fileRow struct {
		id      uuid.UUID
		path    string
		summary string
	}
	filesByProject := map[uuid.UUID][]fileRow{}
	frows, err := pool.Query(ctx, `
SELECT file_id, project_id, path, summary FROM files WHERE present = true ORDER BY project_id, path`)
	if err != nil {
		return Result{}, fmt.Errorf("load files: %w", err)
	}
	for frows.Next() {
		var f fileRow
		var pid uuid.UUID
		if err := frows.Scan(&f.id, &pid, &f.path, &f.summary); err != nil {
			frows.Close()
			return Result{}, fmt.Errorf("scan file: %w", err)
		}
		filesByProject[pid] = append(filesByProject[pid], f)
	}
	if err := frows.Err(); err != nil {
		frows.Close()
		return Result{}, fmt.Errorf("iterate files: %w", err)
	}
	frows.Close()

	var res Result
	now := time.Now().UTC()
	for i, p := range projects {
		files := filesByProject[p.id]
		texts := make([]string, 0, 2+2*len(files))
		texts = append(texts, p.summary, model.ProjectMetadataText(p.name, p.tags))
		for _, f := range files {
			texts = append(texts, f.summary)
		}
		for _, f := range files {
			texts = append(texts, model.FileMetadataText(f.path))
		}
		embedRes, err := embedclient.EmbedBatched(ctx, embedder, texts)
		if err != nil {
			return res, fmt.Errorf("embed project %s: %w", p.id, err)
		}
		if len(embedRes.Vectors) != len(texts) {
			return res, fmt.Errorf("embed project %s: expected %d vectors, got %d", p.id, len(texts), len(embedRes.Vectors))
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			return res, fmt.Errorf("begin project %s: %w", p.id, err)
		}
		if err := replaceProjectVectors(ctx, tx, p.id, embedRes, embedRes.Vectors[0], embedRes.Vectors[1], now); err != nil {
			_ = tx.Rollback(ctx)
			return res, err
		}
		for j, f := range files {
			if err := replaceFileVectors(ctx, tx, f.id, embedRes, embedRes.Vectors[2+j], embedRes.Vectors[2+len(files)+j], now); err != nil {
				_ = tx.Rollback(ctx)
				return res, err
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return res, fmt.Errorf("commit project %s: %w", p.id, err)
		}
		res.Projects++
		res.Files += len(files)
		if (i+1)%50 == 0 || i+1 == len(projects) {
			logger.Info("reindex progress", "projects", i+1, "total_projects", len(projects), "files", res.Files)
		}
	}
	return res, nil
}

func replaceProjectVectors(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, res app.EmbedResult, summaryVec, metaVec []float32, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM project_embeddings WHERE project_id = $1`, projectID); err != nil {
		return fmt.Errorf("clear project summary embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO project_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		projectID, res.ModelID, res.ModelVersion, res.Dimension, vectorLiteral(summaryVec), now); err != nil {
		return fmt.Errorf("insert project summary embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM project_meta_embeddings WHERE project_id = $1`, projectID); err != nil {
		return fmt.Errorf("clear project meta embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO project_meta_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		projectID, res.ModelID, res.ModelVersion, res.Dimension, vectorLiteral(metaVec), now); err != nil {
		return fmt.Errorf("insert project meta embedding: %w", err)
	}
	return nil
}

func replaceFileVectors(ctx context.Context, tx pgx.Tx, fileID uuid.UUID, res app.EmbedResult, summaryVec, metaVec []float32, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM file_embeddings WHERE file_id = $1`, fileID); err != nil {
		return fmt.Errorf("clear file summary embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO file_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		fileID, res.ModelID, res.ModelVersion, res.Dimension, vectorLiteral(summaryVec), now); err != nil {
		return fmt.Errorf("insert file summary embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM file_meta_embeddings WHERE file_id = $1`, fileID); err != nil {
		return fmt.Errorf("clear file meta embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO file_meta_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		fileID, res.ModelID, res.ModelVersion, res.Dimension, vectorLiteral(metaVec), now); err != nil {
		return fmt.Errorf("insert file meta embedding: %w", err)
	}
	return nil
}

// vectorLiteral 将向量格式化为 pgvector 文本字面量（"[x,y,...]"）。
func vectorLiteral(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(fmt.Sprintf("%g", float64(x)))
	}
	b.WriteByte(']')
	return b.String()
}
