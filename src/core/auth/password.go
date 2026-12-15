// Package auth 实现账户密码、登录会话、JWT、PAT 以及 OAuth2 Authorization Code +
// PKCE 授权服务（协议状态机由 github.com/go-oauth2/oauth2/v4 承担，令牌落库与
// JWT/refresh 轮换由本包实现）与预置 admin bootstrap。
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"

	"golang.org/x/crypto/bcrypt"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
)

// 令牌前缀，用于在 Authorization: Bearer 中区分令牌种类。
const (
	PATPrefix       = "fspat_"
	SessionPrefix   = "fss_"
	RefreshPrefix   = "fsr_"
	ConnectorPrefix = "fsc_"
	TicketPrefix    = "fst_"
)

// 密码与随机数参数。
const (
	PasswordMinLength = 8
	passwordGenLen    = 20
	tokenBytes        = 32 // 256 bit 随机数
)

const passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// ValidatePasswordPolicy 检查密码策略（仅 ASCII 可打印、≥8 位、至少字母+数字），
// 返回可直接放入 422 validation.failed 的字段错误（针对 new_password）。
// 校验详情见 app.ValidatePassword。
func ValidatePasswordPolicy(pw string) []apperr.FieldError {
	if err := app.ValidatePassword(pw); err != nil {
		return []apperr.FieldError{{Field: "new_password", Message: err.Error(), Code: "password_policy"}}
	}
	return nil
}

// ValidatePasswordPolicyField 与上同，但使用指定字段名（用于 ADMIN_INITIAL_PASSWORD 等）。
func ValidatePasswordPolicyField(field, pw string) []apperr.FieldError {
	if err := app.ValidatePassword(pw); err != nil {
		return []apperr.FieldError{{Field: field, Message: err.Error(), Code: "password_policy"}}
	}
	return nil
}

// HashPassword 使用 bcrypt 计算密码哈希。
func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// VerifyPassword 校验明文密码与 bcrypt 哈希是否匹配。
func VerifyPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// GeneratePassword 生成一个满足密码策略的随机初始密码（20 位字母数字，无易混淆字符）。
// 生成结果只返回给调用方一次，不得写入日志。
func GeneratePassword() (string, error) {
	for attempt := 0; attempt < 32; attempt++ {
		buf := make([]byte, passwordGenLen)
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		out := make([]byte, passwordGenLen)
		for i, b := range buf {
			out[i] = passwordAlphabet[int(b)%len(passwordAlphabet)]
		}
		pw := string(out)
		if err := app.ValidatePassword(pw); err == nil {
			return pw, nil
		}
	}
	return "", errors.New("failed to generate a password satisfying the policy")
}

// GenerateToken 生成带前缀的随机不透明令牌：prefix + base64url(32 字节)。
// 前缀长度 + 43 字符；返回值只应返回给调用方一次。
func GenerateToken(prefix string) (string, error) {
	buf := make([]byte, tokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// HashToken 返回令牌的 SHA-256 十六进制哈希；数据库只保存该哈希。
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// PKCEChallengeS256 计算 code_verifier 的 S256 code_challenge（base64url 无填充）。
func PKCEChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// GeneratePKCEVerifier 生成 32 字节随机 code_verifier（base64url，43 字符）。
func GeneratePKCEVerifier() (string, error) {
	buf := make([]byte, tokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
