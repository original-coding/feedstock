// Package ingest 实现中心侧项目快照接入：结构/字段/密级/快照 hash 校验、权限、同项目
// 串行锁、幂等、密级继承与变更、嵌入索引与事务原子写入。
//
// 请求体 JSON 的严格解码由 HTTP 层完成（未知字段/类型错误/畸形 JSON 映射为
// ingest.invalid_snapshot）；本包的 ValidateManifest 负责字段约束、校验顺序与快照 hash。
// 校验顺序与错误码见 docs/catalog-search.md 与 spec/errors.md：
//
//	结构（含缺 schema_version）→ 版本/算法 → 空列表 → 密级取值 → 字段约束 → hash 重算
package ingest

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/canonical"
	"github.com/original-coding/feedstock/src/core/model"
)

// 字段上限（与 spec/canonicalization.md、snapshot-manifest.json 一致；长度按 Unicode 码点计）。
const (
	MaxProjectName = 200
	MaxSummary     = 4096
	MaxTags        = 128
	MaxTagLen      = 64
	MaxPath        = 4096
)

var sha256HexRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// ManifestInput 是 POST /connector/ingest 请求体的严格结构。指针字段用于区分“缺失”
// 与零值（缺失的必填字段属于结构非法 → ingest.invalid_snapshot）。
type ManifestInput struct {
	SchemaVersion         *string       `json:"schema_version"`
	SnapshotHashAlgorithm *string       `json:"snapshot_hash_algorithm"`
	SnapshotHash          *string       `json:"snapshot_hash"`
	Project               *ProjectInput `json:"project"`
	Files                 *[]FileInput  `json:"files"`
}

// ProjectInput 是快照中的项目字段。
type ProjectInput struct {
	Name    *string   `json:"name"`
	Summary *string   `json:"summary"`
	Tags    *[]string `json:"tags"`
}

// FileInput 是快照中的文件字段（classification 为连接器解析后的密级）。
type FileInput struct {
	Path           *string `json:"path"`
	ContentHash    *string `json:"content_hash"`
	Summary        *string `json:"summary"`
	Classification *string `json:"classification"`
}

// ManifestFile 是校验后的文件项（保留提交顺序，用于错误字段定位与业务处理）。
type ManifestFile struct {
	Path           string
	ContentHash    string
	Summary        string
	Classification string
}

// Manifest 是校验通过的快照：Project（tags 已排序）与 Files（保留提交顺序）；
// Canonical 为规范化后的快照（files 按 path 排序），用于嵌入与落库。
type Manifest struct {
	SnapshotHash string
	Project      canonical.Project
	Files        []ManifestFile
	Canonical    canonical.Snapshot
}

// InvalidSnapshotError 构造 422 ingest.invalid_snapshot（带字段错误列表）。
func InvalidSnapshotError(fields ...apperr.FieldError) *apperr.Error {
	if len(fields) == 0 {
		fields = []apperr.FieldError{{Field: "body", Message: "snapshot is invalid"}}
	}
	e := apperr.New(apperr.CodeIngestInvalidSnapshot, "The snapshot structure or one of its fields is invalid.")
	e.Fields = fields
	return e
}

// UnsupportedClassificationError 构造 422 ingest.unsupported_classification。
func UnsupportedClassificationError(fields ...apperr.FieldError) *apperr.Error {
	e := apperr.New(apperr.CodeIngestUnsupportedClass, "Only L1 and L2 classifications up to the project maximum classification are supported.")
	if len(fields) > 0 {
		e.Fields = fields
	}
	return e
}

// InvalidSnapshotFromDecode 将 HTTP 层严格 JSON 解码错误（未知字段/类型/畸形/空 body/超限）
// 映射为 ingest.invalid_snapshot，保留字段定位。
func InvalidSnapshotFromDecode(aerr *apperr.Error) *apperr.Error {
	fields := []apperr.FieldError{{Field: "body", Message: "malformed JSON"}}
	if aerr != nil && len(aerr.Fields) > 0 {
		fields = append([]apperr.FieldError(nil), aerr.Fields...)
	}
	return InvalidSnapshotError(fields...)
}

// ValidateManifest 按 docs/catalog-search.md 的顺序校验快照并重算规范化 hash。
//
// 返回的 *apperr.Error 可能是：ingest.invalid_snapshot、version.unsupported、
// ingest.empty_files、ingest.unsupported_classification、ingest.hash_mismatch。
func ValidateManifest(in *ManifestInput) (*Manifest, *apperr.Error) {
	if in == nil {
		return nil, InvalidSnapshotError(apperr.FieldError{Field: "body", Message: "request body is required"})
	}

	// 1. 结构：必填顶层字段缺失 → invalid_snapshot（缺 schema_version 也属于结构非法）。
	var missing []apperr.FieldError
	if in.SchemaVersion == nil {
		missing = append(missing, apperr.FieldError{Field: "schema_version", Message: "is required"})
	}
	if in.SnapshotHashAlgorithm == nil {
		missing = append(missing, apperr.FieldError{Field: "snapshot_hash_algorithm", Message: "is required"})
	}
	if in.SnapshotHash == nil {
		missing = append(missing, apperr.FieldError{Field: "snapshot_hash", Message: "is required"})
	}
	if in.Project == nil {
		missing = append(missing, apperr.FieldError{Field: "project", Message: "is required"})
	}
	if in.Files == nil {
		missing = append(missing, apperr.FieldError{Field: "files", Message: "is required"})
	}
	if len(missing) > 0 {
		return nil, InvalidSnapshotError(missing...)
	}

	// 2. 版本与算法。
	if *in.SchemaVersion != "1" {
		return nil, apperr.New(apperr.CodeVersionUnsupported, `schema_version must be "1"`)
	}
	if *in.SnapshotHashAlgorithm != canonical.Algorithm {
		return nil, apperr.New(apperr.CodeVersionUnsupported, `snapshot_hash_algorithm must be "`+canonical.Algorithm+`"`)
	}

	// 3. 空文件列表。
	files := *in.Files
	if len(files) == 0 {
		return nil, apperr.New(apperr.CodeIngestEmptyFiles, "")
	}

	// 4. 密级取值：出现 L1/L2 之外的值（L3/L4、未知、空串）→ unsupported_classification；
	//    缺失 classification 属于字段约束（第 5 步），不在此处误判为“出现不支持值”。
	var classFields []apperr.FieldError
	for i := range files {
		c := files[i].Classification
		if c == nil {
			continue
		}
		if *c != model.ClassificationL1 && *c != model.ClassificationL2 {
			classFields = append(classFields, apperr.FieldError{
				Field:   fmt.Sprintf("files[%d].classification", i),
				Message: "only L1 and L2 classifications are supported",
			})
		}
	}
	if len(classFields) > 0 {
		return nil, UnsupportedClassificationError(classFields...)
	}

	// 5. 字段约束。
	fields := validateFields(in)
	if len(fields) > 0 {
		return nil, InvalidSnapshotError(fields...)
	}

	// 6. 重算规范化快照 hash 并比对。
	project := canonical.Project{
		Name:    *in.Project.Name,
		Summary: *in.Project.Summary,
		Tags:    append([]string(nil), (*in.Project.Tags)...),
	}
	manifestFiles := make([]ManifestFile, len(files))
	canonicalFiles := make([]canonical.File, len(files))
	for i := range files {
		f := files[i]
		mf := ManifestFile{
			Path:           *f.Path,
			ContentHash:    *f.ContentHash,
			Summary:        *f.Summary,
			Classification: *f.Classification,
		}
		manifestFiles[i] = mf
		canonicalFiles[i] = canonical.File{
			Path:           mf.Path,
			ContentHash:    mf.ContentHash,
			Summary:        mf.Summary,
			Classification: mf.Classification,
		}
	}
	snapshot, err := canonical.Canonicalize(project, canonicalFiles)
	if err != nil {
		return nil, InvalidSnapshotError(apperr.FieldError{Field: "body", Message: err.Error()})
	}
	_, computedHash, err := canonical.CanonicalSnapshotHash(project, canonicalFiles)
	if err != nil {
		return nil, InvalidSnapshotError(apperr.FieldError{Field: "body", Message: err.Error()})
	}
	if computedHash != *in.SnapshotHash {
		return nil, &apperr.Error{
			Code:   apperr.CodeIngestHashMismatch,
			Detail: "The computed snapshot hash does not match snapshot_hash.",
			Fields: []apperr.FieldError{{
				Field:   "snapshot_hash",
				Message: "does not match the canonical snapshot hash",
			}},
			Status: apperr.HTTPStatus(apperr.CodeIngestHashMismatch),
		}
	}

	return &Manifest{
		SnapshotHash: computedHash,
		Project:      snapshot.Project,
		Files:        manifestFiles,
		Canonical:    snapshot,
	}, nil
}

func validateFields(in *ManifestInput) []apperr.FieldError {
	var fields []apperr.FieldError
	p := in.Project

	// project.name
	if p.Name == nil {
		fields = append(fields, apperr.FieldError{Field: "project.name", Message: "is required"})
	} else if !ValidProjectName(*p.Name) {
		fields = append(fields, apperr.FieldError{
			Field:   "project.name",
			Message: fmt.Sprintf("must be 1..%d characters, must not be \".\" or \"..\", and must not contain \"/\" or NUL", MaxProjectName),
		})
	}

	// project.summary
	if p.Summary == nil {
		fields = append(fields, apperr.FieldError{Field: "project.summary", Message: "is required"})
	} else if !validSummary(*p.Summary) {
		fields = append(fields, apperr.FieldError{Field: "project.summary", Message: fmt.Sprintf("must be 1..%d characters and must not contain NUL", MaxSummary)})
	}

	// project.tags
	if p.Tags == nil {
		fields = append(fields, apperr.FieldError{Field: "project.tags", Message: "is required"})
	} else {
		tags := *p.Tags
		if len(tags) > MaxTags {
			fields = append(fields, apperr.FieldError{Field: "project.tags", Message: fmt.Sprintf("must contain at most %d tags", MaxTags)})
		}
		for i, tag := range tags {
			if !validTag(tag) {
				fields = append(fields, apperr.FieldError{
					Field:   fmt.Sprintf("project.tags[%d]", i),
					Message: fmt.Sprintf("must be 1..%d characters and must not contain NUL", MaxTagLen),
				})
			}
		}
	}

	// files
	files := *in.Files
	seenPaths := map[string]int{}
	for i := range files {
		f := files[i]
		idx := fmt.Sprintf("files[%d]", i)
		if f.Path == nil {
			fields = append(fields, apperr.FieldError{Field: idx + ".path", Message: "is required"})
		} else if !ValidFilePath(*f.Path) {
			fields = append(fields, apperr.FieldError{
				Field:   idx + ".path",
				Message: fmt.Sprintf("must be a relative POSIX path of 1..%d characters without empty, \".\" or \"..\" segments and without NUL", MaxPath),
			})
		} else if first, dup := seenPaths[*f.Path]; dup {
			fields = append(fields, apperr.FieldError{
				Field:   idx + ".path",
				Message: fmt.Sprintf("duplicate path (first seen at files[%d])", first),
			})
		} else {
			seenPaths[*f.Path] = i
		}

		if f.ContentHash == nil {
			fields = append(fields, apperr.FieldError{Field: idx + ".content_hash", Message: "is required"})
		} else if !sha256HexRe.MatchString(*f.ContentHash) {
			fields = append(fields, apperr.FieldError{Field: idx + ".content_hash", Message: "must be 64 lowercase hexadecimal characters"})
		}

		if f.Summary == nil {
			fields = append(fields, apperr.FieldError{Field: idx + ".summary", Message: "is required"})
		} else if !validSummary(*f.Summary) {
			fields = append(fields, apperr.FieldError{Field: idx + ".summary", Message: fmt.Sprintf("must be 1..%d characters and must not contain NUL", MaxSummary)})
		}

		if f.Classification == nil {
			fields = append(fields, apperr.FieldError{Field: idx + ".classification", Message: "is required"})
		}
	}

	// snapshot_hash 格式（值是否匹配在 hash 重算阶段判断）。
	if in.SnapshotHash != nil && !sha256HexRe.MatchString(*in.SnapshotHash) {
		fields = append(fields, apperr.FieldError{Field: "snapshot_hash", Message: "must be 64 lowercase hexadecimal characters"})
	}

	return fields
}

// ValidProjectName 校验项目名：1..200 码点，非 "."/".."，不含 "/" 或 NUL。
func ValidProjectName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/\x00") {
		return false
	}
	return utf8.RuneCountInString(name) <= MaxProjectName
}

// ValidFilePath 校验相对 POSIX 路径：1..4096 码点，不以 "/" 开头或结尾，
// 不含空段、"."、".." 段或 NUL。
func ValidFilePath(path string) bool {
	if path == "" || utf8.RuneCountInString(path) > MaxPath {
		return false
	}
	if strings.ContainsRune(path, 0) {
		return false
	}
	if strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") {
		return false
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func validSummary(s string) bool {
	// PostgreSQL text 不接受 NUL 字节；schema 未单独约束 summary 的 NUL，这里显式拒绝，
	// 避免写入阶段 500。
	if s == "" || strings.ContainsRune(s, 0) {
		return false
	}
	return utf8.RuneCountInString(s) <= MaxSummary
}

func validTag(tag string) bool {
	if tag == "" || strings.ContainsRune(tag, 0) {
		return false
	}
	return utf8.RuneCountInString(tag) <= MaxTagLen
}

// classificationRank 返回密级次序（L1=1、L2=2）；未知返回 0。
func classificationRank(c string) int {
	switch c {
	case model.ClassificationL1:
		return 1
	case model.ClassificationL2:
		return 2
	default:
		return 0
	}
}
