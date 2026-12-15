package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
)

// accessClaims 是 access token 的 JWT claims：iss/sub/aud/iat/exp/jti（HS256）。
// 不包含角色、密级或授权声明；权限一律由服务端按当前数据裁决。
type accessClaims struct {
	jwt.RegisteredClaims
}

// IssueAccessToken 为 userID 签发 HS256 JWT access token；返回令牌与过期时间。
func (s *Service) IssueAccessToken(userID uuid.UUID) (string, time.Time, error) {
	now := s.clock.Now().UTC().Truncate(time.Second)
	exp := now.Add(s.cfg.JWTAccessTTL)
	claims := accessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.cfg.JWTIssuer,
			Subject:   userID.String(),
			Audience:  jwt.ClaimStrings{s.cfg.JWTAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte(s.cfg.JWTSecret))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign access token: %w", err)
	}
	return signed, exp, nil
}

// ParseAccessToken 校验 JWT 签名、算法、issuer、audience、有效期，并返回 userID。
// 过期 → auth.token_expired；其余任何问题 → auth.token_invalid。
func (s *Service) ParseAccessToken(raw string) (uuid.UUID, *apperr.Error) {
	if raw == "" {
		return uuid.Nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	claims := &accessClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok || t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, fmt.Errorf("unexpected signing method %q", t.Method.Alg())
		}
		return []byte(s.cfg.JWTSecret), nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(s.cfg.JWTIssuer),
		jwt.WithAudience(s.cfg.JWTAudience),
		jwt.WithTimeFunc(func() time.Time { return s.clock.Now() }),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return uuid.Nil, apperr.FromCode(apperr.CodeAuthTokenExpired)
		}
		return uuid.Nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	sub, err := uuid.Parse(claims.Subject)
	if err != nil || sub == uuid.Nil {
		return uuid.Nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	if claims.ID == "" || claims.IssuedAt == nil {
		return uuid.Nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	return sub, nil
}
