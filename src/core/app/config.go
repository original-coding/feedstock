// Package app 定义中心的进程级配置、可注入时钟、依赖集合与 embedding 抽象。
package app

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	connectorcert "github.com/original-coding/feedstock/src/core/connectors/cert"
)

// Config 是中心运行配置，全部来自环境变量（见 LoadConfig）。
//
// 默认值面向本地开发；生产/Compose 通过环境变量覆盖（见 docs/deployment.md）。
type Config struct {
	// 数据库与监听
	DatabaseURL string
	HTTPAddr    string
	TLSCertFile string
	TLSKeyFile  string
	WebOrigin   string
	WebOrigins  []string
	// WebDistDir 是开发/测试用的磁盘 Web 资源目录（WEB_DIST_DIR）。目录存在时优先于
	// 构建期嵌入资源；生产镜像不含该目录，直接使用嵌入资源。
	WebDistDir string

	// 认证与令牌
	JWTSecret    string
	JWTIssuer    string
	JWTAudience  string
	JWTAccessTTL time.Duration
	RefreshTTL   time.Duration
	SessionTTL   time.Duration
	OAuthCodeTTL time.Duration
	CookieSecure bool

	// 授权、ticket、连接器
	GrantPendingTTL       time.Duration
	GrantDefaultDays      int
	TicketTTL             time.Duration
	ConnectorOfflineAfter time.Duration

	// 部署 CA 与连接器证书签发（docs/adr/0011-deployment-ca-and-connector-enrollment.md）
	//
	// 仅当 ConnectorCACertFile 与 ConnectorCAKeyFile 同时配置且有效时启用签发；
	// 仅配置证书时 GET /api/v1/ca 可用但签发 503；均未配置时二者均 503 且不阻止启动。
	ConnectorCACertFile         string
	ConnectorCAKeyFile          string
	ConnectorCertTTL            time.Duration
	ConnectorCertAllowedDomains []string
	ConnectorCertAllowedCIDRs   []string
	ConnectorCertMaxSANs        int

	// 启动 bootstrap
	AdminUsername        string
	AdminInitialPassword string
	AdminPasswordFile    string

	// Embedding 与检索（摘要/元数据向量 + 多路加权 RRF）
	EmbeddingURL     string
	EmbeddingTimeout time.Duration
	SemanticMinScore float64 // 摘要向量通道准入下限
	MetadataMinScore float64 // 元数据向量通道准入下限
	RRFK             int     // RRF 平滑常数
	CandidateK       int     // 每通道/融合候选深度
	LexicalWeight    float64 // 词法组默认缩放
	MetadataWeight   float64 // 元数据向量组默认缩放
	SemanticWeight   float64 // 摘要向量组默认缩放

	// 时钟偏移与日志
	ClockOffset time.Duration
	LogLevel    string
}

// 默认值常量。测试与文档可引用。
const (
	DefaultHTTPAddr  = ":8443"
	DefaultWebOrigin = "https://localhost:8443"
	// DefaultWebDistDir 仅作为本地开发/测试的磁盘覆盖目录；目录不存在时回退嵌入资源。
	DefaultWebDistDir            = "web/dist"
	DefaultJWTIssuer             = "feedstock-center"
	DefaultJWTAudience           = "feedstock-api"
	DefaultJWTAccessTTL          = 30 * time.Minute
	DefaultRefreshTTL            = 8 * time.Hour
	DefaultSessionTTL            = 8 * time.Hour
	DefaultOAuthCodeTTL          = 2 * time.Minute
	DefaultGrantPendingTTL       = 7 * 24 * time.Hour
	DefaultGrantDefaultDays      = 90
	DefaultTicketTTL             = 5 * time.Minute
	DefaultConnectorOfflineAfter = 60 * time.Second
	DefaultConnectorCertTTL      = 720 * time.Hour
	DefaultConnectorCertMaxSANs  = 8
	// DefaultConnectorAllowedDomainSuffix 是连接器自动域名后缀；安装器与中心默认允许该后缀。
	DefaultConnectorAllowedDomainSuffix = "feedstock-connector.internal"
	DefaultAdminUsername                = "admin"
	DefaultAdminPasswordFile            = "tmp/admin-initial-password"
	DefaultEmbeddingURL                 = "http://127.0.0.1:8080"
	DefaultEmbeddingTimeout             = 10 * time.Second
	DefaultSemanticMinScore             = 0.50
	DefaultMetadataMinScore             = 0.58
	DefaultRRFK                         = 5
	DefaultCandidateK                   = 100
	DefaultLexicalWeight                = 1.0
	DefaultMetadataWeight               = 1.0
	DefaultSemanticWeight               = 1.0
	DefaultLogLevel                     = "info"
	DefaultDatabaseURL                  = "postgres://feedstock:feedstock@127.0.0.1:55432/feedstock_test?sslmode=disable"
)

// DefaultConfig 返回一份带默认值的配置（不含环境变量读取）。
func DefaultConfig() *Config {
	return &Config{
		DatabaseURL:                 DefaultDatabaseURL,
		HTTPAddr:                    DefaultHTTPAddr,
		WebOrigin:                   DefaultWebOrigin,
		WebDistDir:                  DefaultWebDistDir,
		JWTIssuer:                   DefaultJWTIssuer,
		JWTAudience:                 DefaultJWTAudience,
		JWTAccessTTL:                DefaultJWTAccessTTL,
		RefreshTTL:                  DefaultRefreshTTL,
		SessionTTL:                  DefaultSessionTTL,
		OAuthCodeTTL:                DefaultOAuthCodeTTL,
		CookieSecure:                true,
		GrantPendingTTL:             DefaultGrantPendingTTL,
		GrantDefaultDays:            DefaultGrantDefaultDays,
		TicketTTL:                   DefaultTicketTTL,
		ConnectorOfflineAfter:       DefaultConnectorOfflineAfter,
		ConnectorCertTTL:            DefaultConnectorCertTTL,
		ConnectorCertMaxSANs:        DefaultConnectorCertMaxSANs,
		ConnectorCertAllowedDomains: []string{DefaultConnectorAllowedDomainSuffix},
		AdminUsername:               DefaultAdminUsername,
		AdminPasswordFile:           DefaultAdminPasswordFile,
		EmbeddingURL:                DefaultEmbeddingURL,
		EmbeddingTimeout:            DefaultEmbeddingTimeout,
		SemanticMinScore:            DefaultSemanticMinScore,
		MetadataMinScore:            DefaultMetadataMinScore,
		RRFK:                        DefaultRRFK,
		CandidateK:                  DefaultCandidateK,
		LexicalWeight:               DefaultLexicalWeight,
		MetadataWeight:              DefaultMetadataWeight,
		SemanticWeight:              DefaultSemanticWeight,
		LogLevel:                    DefaultLogLevel,
	}
}

// LoadConfig 从环境变量读取配置，未设置的项采用默认值。
// 只做格式解析；是否满足 serve 要求由 ValidateForServe 检查，migrate 只需数据库。
func LoadConfig() (*Config, error) {
	cfg := DefaultConfig()
	var err error

	cfg.DatabaseURL = envString("DATABASE_URL", cfg.DatabaseURL)
	cfg.HTTPAddr = envString("HTTP_ADDR", cfg.HTTPAddr)
	cfg.TLSCertFile = envString("TLS_CERT_FILE", "")
	cfg.TLSKeyFile = envString("TLS_KEY_FILE", "")
	cfg.WebOrigin = strings.TrimRight(envString("WEB_ORIGIN", cfg.WebOrigin), "/")
	cfg.WebOrigins = []string{cfg.WebOrigin}
	cfg.WebDistDir = envString("WEB_DIST_DIR", cfg.WebDistDir)

	cfg.JWTSecret = os.Getenv("JWT_SECRET")
	cfg.JWTIssuer = envString("JWT_ISSUER", cfg.JWTIssuer)
	cfg.JWTAudience = envString("JWT_AUDIENCE", cfg.JWTAudience)
	if cfg.JWTAccessTTL, err = envDuration("JWT_ACCESS_TTL", cfg.JWTAccessTTL); err != nil {
		return nil, err
	}
	if cfg.RefreshTTL, err = envDuration("REFRESH_TTL", cfg.RefreshTTL); err != nil {
		return nil, err
	}
	if cfg.SessionTTL, err = envDuration("SESSION_TTL", cfg.SessionTTL); err != nil {
		return nil, err
	}
	if cfg.OAuthCodeTTL, err = envDuration("OAUTH_CODE_TTL", cfg.OAuthCodeTTL); err != nil {
		return nil, err
	}
	if cfg.CookieSecure, err = envBool("COOKIE_SECURE", cfg.CookieSecure); err != nil {
		return nil, err
	}

	if cfg.GrantPendingTTL, err = envDuration("GRANT_PENDING_TTL", cfg.GrantPendingTTL); err != nil {
		return nil, err
	}
	if cfg.GrantDefaultDays, err = envInt("GRANT_DEFAULT_DAYS", cfg.GrantDefaultDays); err != nil {
		return nil, err
	}
	if cfg.TicketTTL, err = envDuration("TICKET_TTL", cfg.TicketTTL); err != nil {
		return nil, err
	}
	if cfg.ConnectorOfflineAfter, err = envDuration("CONNECTOR_OFFLINE_AFTER", cfg.ConnectorOfflineAfter); err != nil {
		return nil, err
	}

	// 部署 CA 与连接器证书签发（CA 材料默认未配置，签发功能关闭；默认允许连接器自动域名后缀；
	// 显式配置非法在 ValidateForServe 中启动失败）。
	cfg.ConnectorCACertFile = envString("CONNECTOR_CA_CERT_FILE", "")
	cfg.ConnectorCAKeyFile = envString("CONNECTOR_CA_KEY_FILE", "")
	if cfg.ConnectorCertTTL, err = envDuration("CONNECTOR_CERT_TTL", cfg.ConnectorCertTTL); err != nil {
		return nil, err
	}
	// 未设置时使用默认连接器自动域名后缀；显式设置为空串可清空默认允许域名。
	if _, ok := os.LookupEnv("CONNECTOR_CERT_ALLOWED_DOMAINS"); ok {
		cfg.ConnectorCertAllowedDomains = envList("CONNECTOR_CERT_ALLOWED_DOMAINS")
	}
	cfg.ConnectorCertAllowedCIDRs = envList("CONNECTOR_CERT_ALLOWED_CIDRS")
	if cfg.ConnectorCertMaxSANs, err = envInt("CONNECTOR_CERT_MAX_SANS", cfg.ConnectorCertMaxSANs); err != nil {
		return nil, err
	}

	cfg.AdminUsername = envString("ADMIN_USERNAME", cfg.AdminUsername)
	cfg.AdminInitialPassword = os.Getenv("ADMIN_INITIAL_PASSWORD")
	cfg.AdminPasswordFile = envString("ADMIN_PASSWORD_FILE", cfg.AdminPasswordFile)

	cfg.EmbeddingURL = strings.TrimRight(envString("EMBEDDING_URL", cfg.EmbeddingURL), "/")
	if cfg.EmbeddingTimeout, err = envDuration("EMBEDDING_TIMEOUT", cfg.EmbeddingTimeout); err != nil {
		return nil, err
	}
	if cfg.SemanticMinScore, err = envFloat("SEMANTIC_MIN_SCORE", cfg.SemanticMinScore); err != nil {
		return nil, err
	}
	if cfg.MetadataMinScore, err = envFloat("METADATA_MIN_SCORE", cfg.MetadataMinScore); err != nil {
		return nil, err
	}
	if cfg.RRFK, err = envInt("RRF_K", cfg.RRFK); err != nil {
		return nil, err
	}
	if cfg.CandidateK, err = envInt("CANDIDATE_K", cfg.CandidateK); err != nil {
		return nil, err
	}
	if cfg.LexicalWeight, err = envFloat("LEXICAL_WEIGHT", cfg.LexicalWeight); err != nil {
		return nil, err
	}
	if cfg.MetadataWeight, err = envFloat("METADATA_WEIGHT", cfg.MetadataWeight); err != nil {
		return nil, err
	}
	if cfg.SemanticWeight, err = envFloat("SEMANTIC_WEIGHT", cfg.SemanticWeight); err != nil {
		return nil, err
	}

	// E2E 通过 CLOCK_OFFSET 注入时钟偏移。
	if offsetRaw := os.Getenv("CLOCK_OFFSET"); offsetRaw != "" {
		if cfg.ClockOffset, err = parseDuration(offsetRaw); err != nil {
			return nil, fmt.Errorf("invalid CLOCK_OFFSET: %w", err)
		}
	}
	cfg.LogLevel = strings.ToLower(envString("LOG_LEVEL", cfg.LogLevel))

	return cfg, nil
}

// ValidateForServe 校验 serve 所需配置。错误信息不包含秘密值本身。
func (c *Config) ValidateForServe() error {
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return errors.New("DATABASE_URL is required")
	}
	if c.HTTPAddr == "" {
		return errors.New("HTTP_ADDR is required")
	}
	if c.WebOrigin == "" || !strings.HasPrefix(c.WebOrigin, "https://") && !strings.HasPrefix(c.WebOrigin, "http://") {
		return errors.New("WEB_ORIGIN must be an absolute http(s) URL")
	}
	if len(c.JWTSecret) < 32 {
		return errors.New("JWT_SECRET must be set and at least 32 characters")
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return errors.New("TLS_CERT_FILE and TLS_KEY_FILE must be set together")
	}
	if c.JWTAccessTTL <= 0 || c.RefreshTTL <= 0 || c.SessionTTL <= 0 || c.OAuthCodeTTL <= 0 {
		return errors.New("token TTLs must be positive")
	}
	if c.TicketTTL <= 0 || c.GrantPendingTTL <= 0 || c.ConnectorOfflineAfter <= 0 {
		return errors.New("ticket/grant/connector TTLs must be positive")
	}
	if c.GrantDefaultDays < 1 || c.GrantDefaultDays > 3650 {
		return errors.New("GRANT_DEFAULT_DAYS must be between 1 and 3650")
	}
	if c.SemanticMinScore < 0 || c.SemanticMinScore > 1 {
		return errors.New("SEMANTIC_MIN_SCORE must be between 0 and 1")
	}
	if c.MetadataMinScore < 0 || c.MetadataMinScore > 1 {
		return errors.New("METADATA_MIN_SCORE must be between 0 and 1")
	}
	if c.RRFK < 1 || c.RRFK > 1000 {
		return errors.New("RRF_K must be between 1 and 1000")
	}
	if c.CandidateK < 1 || c.CandidateK > 500 {
		return errors.New("CANDIDATE_K must be between 1 and 500")
	}
	if c.LexicalWeight < 0 || c.LexicalWeight > 5 || c.MetadataWeight < 0 || c.MetadataWeight > 5 || c.SemanticWeight < 0 || c.SemanticWeight > 5 {
		return errors.New("LEXICAL_WEIGHT/METADATA_WEIGHT/SEMANTIC_WEIGHT must be between 0 and 5")
	}
	if c.AdminUsername == "" {
		return errors.New("ADMIN_USERNAME must not be empty")
	}
	if err := c.validateConnectorCertificate(); err != nil {
		return err
	}
	return nil
}

// validateConnectorCertificate 校验 CONNECTOR_CERT_* 策略配置，并在显式配置 CA 材料时
// 读取/解析/匹配证书与私钥（仅依赖文件路径；错误不含秘密或文件内容）。显式配置但不可读、
// 无效或不匹配属于启动失败；均未配置时视为功能关闭，不阻止启动。
func (c *Config) validateConnectorCertificate() error {
	if _, err := connectorcert.NewPolicy(connectorcert.Settings{
		TTL:            c.ConnectorCertTTL,
		AllowedDomains: c.ConnectorCertAllowedDomains,
		AllowedCIDRs:   c.ConnectorCertAllowedCIDRs,
		MaxSANs:        c.ConnectorCertMaxSANs,
	}); err != nil {
		return err
	}
	if c.ConnectorCACertFile == "" && c.ConnectorCAKeyFile == "" {
		return nil
	}
	if _, err := connectorcert.LoadCA(c.ConnectorCACertFile, c.ConnectorCAKeyFile); err != nil {
		return err
	}
	return nil
}

// ValidateForMigrate 校验 migrate 所需的最小配置。
func (c *Config) ValidateForMigrate() error {
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return errors.New("DATABASE_URL is required")
	}
	return nil
}

// ValidateAdminInitialPassword 校验显式配置的初始密码是否符合密码策略。
// 只返回通用错误，不回显密码。
func (c *Config) ValidateAdminInitialPassword() error {
	if c.AdminInitialPassword == "" {
		return nil
	}
	if err := ValidatePassword(c.AdminInitialPassword); err != nil {
		return fmt.Errorf("ADMIN_INITIAL_PASSWORD does not satisfy the password policy: %s", err.Error())
	}
	return nil
}

// ValidatePassword 检查密码策略：仅 ASCII 可打印字符（0x20-0x7E）、至少 8 位、
// 至少包含一个字母和一个数字。返回的错误信息不含密码本身。
func ValidatePassword(pw string) error {
	if len(pw) < 8 {
		return errors.New("must be at least 8 characters")
	}
	hasLetter := false
	hasDigit := false
	for i := 0; i < len(pw); i++ {
		c := pw[i]
		if c < 0x20 || c > 0x7E {
			return errors.New("must contain only printable ASCII characters")
		}
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			hasLetter = true
		case c >= '0' && c <= '9':
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return errors.New("must contain at least one letter and one digit")
	}
	return nil
}

func envString(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		if v == "" {
			return ""
		}
		return v
	}
	return def
}

func envDuration(name string, def time.Duration) (time.Duration, error) {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return def, nil
	}
	d, err := parseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", name, err)
	}
	return d, nil
}

// envList 读取逗号分隔列表（去首尾空白；未设置或空串返回 nil）。
// 空项保留为空字符串，由后续策略校验拒绝，避免静默忽略宽松/错误配置。
func envList(name string) []string {
	raw, ok := os.LookupEnv(name)
	if !ok || raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func envInt(name string, def int) (int, error) {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("invalid %s: must be an integer", name)
	}
	return n, nil
}

func envFloat(name string, def float64) (float64, error) {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: must be a number", name)
	}
	return f, nil
}

func envBool(name string, def bool) (bool, error) {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false, fmt.Errorf("invalid %s: must be a boolean", name)
	}
	return b, nil
}

// parseDuration 接受 Go duration（如 "30m"、"8h"）或整数秒。
func parseDuration(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if n, err := strconv.Atoi(raw); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, errors.New("must be a duration such as 30m, 8h or an integer number of seconds")
	}
	return d, nil
}
