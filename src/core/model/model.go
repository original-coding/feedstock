// Package model 定义中心领域数据结构，字段与数据库表（src/core/migrations）对齐。
//
// 时间统一为 UTC；HTTP 响应中的时间格式由 surfaces/http 统一序列化为带 Z 的
// RFC3339（秒精度）。JSON tag 尽量与 spec/openapi/center-v1.yaml 对齐；需要
// 额外派生字段（如 access_status、connector_online）的响应由 HTTP 层组装。
package model

import (
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// 密级、发现性、动作、状态等枚举值。数据库 CHECK 约束与之一致。
const (
	ClassificationL1 = "L1"
	ClassificationL2 = "L2"

	DiscoverabilityPublic     = "public"
	DiscoverabilityRestricted = "restricted"
	DiscoverabilityHidden     = "hidden"

	ActionView         = "view"
	ActionFetchRaw     = "fetch_raw"
	ActionManageGrants = "manage_grants"

	GrantStatePending  = "pending"
	GrantStateActive   = "active"
	GrantStateRejected = "rejected"
	GrantStateRevoked  = "revoked"
	GrantStateExpired  = "expired"

	SubjectTypeUser  = "user"
	SubjectTypeGroup = "group"

	ResourceTypeProject = "project"
	ResourceTypeFile    = "file"

	ActorTypeUser      = "user"
	ActorTypeConnector = "connector"
	ActorTypeSystem    = "system"

	DecisionAllow    = "allow"
	DecisionDeny     = "deny"
	DecisionPending  = "pending"
	DecisionRecorded = "recorded"
	DecisionExpired  = "expired"
)

// User 是用户账户。PasswordHash 永不序列化；password_change_required 不属于
// User 契约字段（登录响应单独返回），因此不输出。
type User struct {
	UserID                 uuid.UUID `json:"user_id"`
	Username               string    `json:"username"`
	DisplayName            string    `json:"display_name"`
	PasswordHash           string    `json:"-"`
	IsAdmin                bool      `json:"is_admin"`
	Enabled                bool      `json:"enabled"`
	PasswordChangeRequired bool      `json:"-"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"-"`
}

// UserRef 是用户引用（owner、decided_by 等）。
type UserRef struct {
	UserID      uuid.UUID `json:"user_id"`
	DisplayName string    `json:"display_name"`
}

// Ref 返回用户的引用形式。
func (u *User) Ref() UserRef {
	if u == nil {
		return UserRef{}
	}
	return UserRef{UserID: u.UserID, DisplayName: u.DisplayName}
}

// LoginSession 是网页登录会话；仅存 token 的 SHA-256 哈希。
type LoginSession struct {
	SessionID uuid.UUID
	TokenHash string
	UserID    uuid.UUID
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt *time.Time
}

// OAuthCode 是 OAuth2 授权码；仅存哈希。
type OAuthCode struct {
	CodeID              uuid.UUID
	CodeHash            string
	UserID              uuid.UUID
	ClientID            string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	CreatedAt           time.Time
	ExpiresAt           time.Time
	UsedAt              *time.Time
}

// OAuthRefreshToken 是 OAuth2 refresh token；仅存哈希，支持轮换链。
type OAuthRefreshToken struct {
	RefreshID      uuid.UUID
	TokenHash      string
	UserID         uuid.UUID
	ClientID       string
	FamilyID       uuid.UUID
	ParentHash     *string
	ReplacedByHash *string
	CreatedAt      time.Time
	ExpiresAt      time.Time
	RevokedAt      *time.Time
}

// PAT 是个人访问令牌；仅存哈希。
type PAT struct {
	PatID      uuid.UUID  `json:"pat_id"`
	UserID     uuid.UUID  `json:"-"`
	Name       string     `json:"name"`
	TokenHash  string     `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"-"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// Group 是用户组；Owner 在响应中展开为 UserRef。
type Group struct {
	GroupID   uuid.UUID `json:"group_id"`
	Name      string    `json:"name"`
	OwnerID   uuid.UUID `json:"-"`
	Owner     UserRef   `json:"owner"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"-"`
}

// Connector 是连接器元数据。凭据只存哈希，绝不输出。
type Connector struct {
	ConnectorID         uuid.UUID  `json:"connector_id"`
	Name                *string    `json:"name,omitempty"` // 可选人读名称；nil 表示未命名
	OwnerID             uuid.UUID  `json:"-"`
	Owner               UserRef    `json:"owner"`
	CredentialHash      *string    `json:"-"`
	CredentialCreatedAt *time.Time `json:"-"`
	Online              bool       `json:"online"`
	FetchURL            *string    `json:"fetch_url,omitempty"`
	SoftwareVersion     *string    `json:"software_version,omitempty"`
	DiskCapacityBytes   *int64     `json:"disk_capacity_bytes,omitempty"`
	DiskUsedBytes       *int64     `json:"disk_used_bytes,omitempty"`
	LastSeenAt          *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"-"`
}

// Project 是项目（数据源 + 项目名唯一）。DB 列 summary 对应 API 的 project_summary。
type Project struct {
	ProjectID                uuid.UUID `json:"project_id"`
	ConnectorID              uuid.UUID `json:"connector_id"`
	ProjectName              string    `json:"project_name"`
	OwnerID                  uuid.UUID `json:"-"`
	Summary                  string    `json:"project_summary"`
	Tags                     []string  `json:"tags"`
	ProjectMaxClassification string    `json:"project_max_classification"`
	Discoverability          string    `json:"discoverability"`
	CurrentSnapshotHash      *string   `json:"-"`
	CreatedAt                time.Time `json:"created_at"`
	UpdatedAt                time.Time `json:"updated_at"`
}

// File 是文件（项目 + 路径唯一）。present=false 表示已移出当前快照。
type File struct {
	FileID          uuid.UUID `json:"file_id"`
	ProjectID       uuid.UUID `json:"project_id"`
	Path            string    `json:"path"`
	Summary         string    `json:"summary"`
	Classification  string    `json:"classification"`
	Discoverability string    `json:"discoverability"`
	ContentHash     string    `json:"content_hash"`
	Present         bool      `json:"-"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// FileVersion 是文件历史版本，不删除。
type FileVersion struct {
	VersionID   uuid.UUID `json:"version_id"`
	FileID      uuid.UUID `json:"file_id"`
	ContentHash string    `json:"content_hash"`
	Summary     string    `json:"summary"`
	CreatedAt   time.Time `json:"created_at"`
}

// Grant 是授权记录。Resources 由 grant_resources 展开并保持 ordinal 顺序。
// PendingExpiresAt 仅 pending 有意义；ExpiresAt 按 API 语义由服务端计算输出。
type Grant struct {
	GrantID          uuid.UUID       `json:"grant_id"`
	SubjectType      string          `json:"-"`
	SubjectID        uuid.UUID       `json:"-"`
	Action           string          `json:"action"`
	State            string          `json:"state"`
	Purpose          string          `json:"purpose"`
	CreatedBy        uuid.UUID       `json:"-"`
	RequestedDays    int             `json:"-"`
	PendingExpiresAt *time.Time      `json:"-"`
	ExpiresAt        *time.Time      `json:"-"`
	DecidedAt        *time.Time      `json:"-"`
	DecidedBy        *uuid.UUID      `json:"-"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"-"`
	Resources        []GrantResource `json:"-"`
}

// GrantResource 是授权资源项。project_id 对项目级与文件级授权都必须填写；
// file_id 仅文件级授权填写。
type GrantResource struct {
	GrantID        uuid.UUID  `json:"-"`
	ResourceType   string     `json:"type"`
	ResourceID     uuid.UUID  `json:"id"`
	ProjectID      uuid.UUID  `json:"project_id"`
	FileID         *uuid.UUID `json:"file_id,omitempty"`
	Classification string     `json:"classification"`
	Ordinal        int        `json:"-"`
}

// Ticket 是一次性取数 ticket；仅存哈希。
type Ticket struct {
	TicketID        uuid.UUID  `json:"-"`
	TicketHash      string     `json:"-"`
	UserID          uuid.UUID  `json:"user_id"`
	ConnectorID     uuid.UUID  `json:"connector_id"`
	FileID          uuid.UUID  `json:"file_id"`
	FileHash        string     `json:"file_hash"`
	Action          string     `json:"action"`
	CreatedAt       time.Time  `json:"created_at"`
	ExpiresAt       time.Time  `json:"expires_at"`
	UsedAt          *time.Time `json:"used_at,omitempty"`
	UsedByConnector *uuid.UUID `json:"used_by_connector_id,omitempty"`
}

// AuditActor 是审计事件操作者。Username/DisplayName 仅查询时按当前用户记录补充（user actor）；
// ConnectorName 仅查询时按当前连接器记录补充（connector actor，连接器对调用方可见且已命名）。
type AuditActor struct {
	Type          string `json:"type"`
	ID            string `json:"id"`
	Username      string `json:"username,omitempty"`
	DisplayName   string `json:"display_name,omitempty"`
	ConnectorName string `json:"connector_name,omitempty"`
}

// AuditResource 是审计事件资源定位。GroupName、DisplayName、ProjectName、ConnectorName
// 仅查询时按当前记录补充，且名称仅对调用方可见的资源返回（不存名称快照）。
type AuditResource struct {
	Type          string `json:"type"`
	ID            string `json:"id,omitempty"`
	ConnectorID   string `json:"connector_id,omitempty"`
	ProjectID     string `json:"project_id,omitempty"`
	Path          string `json:"path,omitempty"`
	GroupName     string `json:"group_name,omitempty"`
	DisplayName   string `json:"display_name,omitempty"`
	ProjectName   string `json:"project_name,omitempty"`
	ConnectorName string `json:"connector_name,omitempty"`
}

// AuditNetwork 是审计事件记录的操作请求 TCP 对端 IP（按最小披露原则不记录端口）。
type AuditNetwork struct {
	IP string `json:"ip"`
}

// AuditEvent 是审计事件（只追加）。OccurredAt 在 API 中以 UTC RFC3339 输出。
// Network 仅 HTTP 请求触发的审计事件携带，后台/系统事件缺省。
type AuditEvent struct {
	SchemaVersion string        `json:"schema_version,omitempty"`
	EventID       uuid.UUID     `json:"event_id"`
	OccurredAt    time.Time     `json:"occurred_at"`
	Actor         AuditActor    `json:"actor"`
	Action        string        `json:"action"`
	Resource      AuditResource `json:"resource"`
	Decision      string        `json:"decision"`
	Reason        string        `json:"reason"`
	RequestID     string        `json:"request_id"`
	Network       *AuditNetwork `json:"network,omitempty"`
}

// AuditPage 是审计查询结果页（spec AuditPage）。
type AuditPage struct {
	Items    []AuditEvent `json:"items"`
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Total    int          `json:"total"`
}

// ProjectMetadataText 返回项目元数据文本：项目名称 + 排序后的标签（空格分隔），按行连接。
// 只用于项目元数据向量与名称/标签词法匹配；摘要向量只由 ProjectSummary 生成，不包含名称/标签。
func ProjectMetadataText(name string, tags []string) string {
	parts := make([]string, 0, 2)
	if name != "" {
		parts = append(parts, name)
	}
	if len(tags) > 0 {
		sorted := append([]string(nil), tags...)
		sort.Strings(sorted)
		parts = append(parts, strings.Join(sorted, " "))
	}
	return strings.Join(parts, "\n")
}

// FileMetadataText 返回文件元数据文本：文件路径本身；文件元数据只用文件自身信息。
func FileMetadataText(path string) string {
	return path
}

// ProjectSearchText 返回项目描述符的文本拼接：项目名称、标签（空格分隔）与项目摘要，按行连接。
// 摘要关键词通道由 search 按字段分别归一化并用分隔符隔离（避免跨字段拼出子串或二元组），不直接使用本函数；
// 摘要向量只由项目摘要生成，文件摘要关键词只使用文件摘要。
func ProjectSearchText(name, summary string, tags []string) string {
	parts := make([]string, 0, 3)
	if name != "" {
		parts = append(parts, name)
	}
	if len(tags) > 0 {
		parts = append(parts, strings.Join(tags, " "))
	}
	parts = append(parts, summary)
	return strings.Join(parts, "\n")
}
