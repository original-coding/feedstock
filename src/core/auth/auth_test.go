package auth

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
)

func TestValidatePasswordPolicy(t *testing.T) {
	valid := []string{"Passw0rd", "abcd1234", "A1b2c3d4!", "~!@#$%^&*()a1", "     a1 "}
	for _, pw := range valid {
		if fields := ValidatePasswordPolicy(pw); len(fields) != 0 {
			t.Errorf("password %q should be valid, got %v", pw, fields)
		}
	}
	invalid := []string{
		"",           // too short
		"abc123",     // too short
		"abcdefgh",   // no digit
		"12345678",   // no letter
		"passw0rd\t", // non-printable ASCII
		"passw0rd中",  // non-ASCII
		"pässw0rd",   // non-ASCII
	}
	for _, pw := range invalid {
		fields := ValidatePasswordPolicy(pw)
		if len(fields) == 0 {
			t.Errorf("password %q should be rejected", pw)
			continue
		}
		if fields[0].Field != "new_password" {
			t.Errorf("field=%q want new_password", fields[0].Field)
		}
	}
}

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("Passw0rd!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if strings.Contains(hash, "Passw0rd") || !strings.HasPrefix(hash, "$2") {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if !VerifyPassword(hash, "Passw0rd!") {
		t.Error("correct password should verify")
	}
	if VerifyPassword(hash, "Passw0rd?") {
		t.Error("wrong password must not verify")
	}
}

func TestGeneratePasswordSatisfiesPolicy(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		pw, err := GeneratePassword()
		if err != nil {
			t.Fatalf("GeneratePassword: %v", err)
		}
		if err := app.ValidatePassword(pw); err != nil {
			t.Fatalf("generated password %q violates policy: %v", pw, err)
		}
		if seen[strings.ToLower(pw)] {
			t.Fatalf("duplicate generated password")
		}
		seen[strings.ToLower(pw)] = true
	}
}

func TestGenerateTokenAndHash(t *testing.T) {
	tok, err := GenerateToken(PATPrefix)
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if !strings.HasPrefix(tok, PATPrefix) {
		t.Errorf("token %q missing prefix", tok)
	}
	body := strings.TrimPrefix(tok, PATPrefix)
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("token body is not base64url: %v", err)
	}
	if len(raw) != 32 {
		t.Errorf("random part=%d bytes want 32", len(raw))
	}
	if HashToken(tok) == tok || len(HashToken(tok)) != 64 {
		t.Errorf("unexpected hash %q", HashToken(tok))
	}
	if HashToken(tok) != HashToken(tok) {
		t.Error("hash must be deterministic")
	}
}

// RFC 7636 附录 B 的独立测试向量。
func TestPKCEChallengeS256RFCVector(t *testing.T) {
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	want := "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got := PKCEChallengeS256(verifier); got != want {
		t.Fatalf("PKCE challenge=%q want %q", got, want)
	}
	v, err := GeneratePKCEVerifier()
	if err != nil {
		t.Fatalf("GeneratePKCEVerifier: %v", err)
	}
	if len(v) != 43 {
		t.Errorf("verifier len=%d want 43", len(v))
	}
	if c := PKCEChallengeS256(v); len(c) != 43 || c == v {
		t.Errorf("unexpected challenge %q for verifier", c)
	}
}

func newJWTTestService(secret string, ttl time.Duration, clock app.Clock) *Service {
	cfg := app.DefaultConfig()
	cfg.JWTSecret = secret
	cfg.JWTAccessTTL = ttl
	cfg.JWTIssuer = "feedstock-center"
	cfg.JWTAudience = "feedstock-api"
	return &Service{cfg: cfg, clock: clock}
}

func TestJWTAccessTokenIssueAndParse(t *testing.T) {
	clock := app.NewFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	svc := newJWTTestService("0123456789abcdef0123456789abcdef", 30*time.Minute, clock)
	uid := uuid.New()
	tok, exp, err := svc.IssueAccessToken(uid)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	if !exp.Equal(clock.Now().Add(30 * time.Minute)) {
		t.Errorf("exp=%v want %v", exp, clock.Now().Add(30*time.Minute))
	}
	// 独立解析 claims，验证 iss/sub/aud/iat/exp/jti，且不含角色/权限声明。
	parsed, err := jwt.Parse(tok, func(jt *jwt.Token) (any, error) {
		if jt.Method.Alg() != "HS256" {
			t.Errorf("alg=%s want HS256", jt.Method.Alg())
		}
		return []byte("0123456789abcdef0123456789abcdef"), nil
	})
	if err != nil || !parsed.Valid {
		t.Fatalf("independent parse failed: %v", err)
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		t.Fatalf("unexpected claims type")
	}
	if claims["iss"] != "feedstock-center" || claims["sub"] != uid.String() {
		t.Errorf("unexpected standard claims: %v", claims)
	}
	switch aud := claims["aud"].(type) {
	case string:
		if aud != "feedstock-api" {
			t.Errorf("aud=%q", aud)
		}
	case []any:
		if len(aud) != 1 || aud[0] != "feedstock-api" {
			t.Errorf("aud=%v", aud)
		}
	default:
		t.Errorf("unexpected aud type %T", claims["aud"])
	}
	if claims["jti"] == "" || claims["iat"] == nil || claims["exp"] == nil {
		t.Errorf("missing jti/iat/exp: %v", claims)
	}
	for _, forbidden := range []string{"role", "roles", "is_admin", "admin", "scope", "permissions", "classification"} {
		if _, ok := claims[forbidden]; ok {
			t.Errorf("access token must not contain %q claim", forbidden)
		}
	}
	if int64(claims["exp"].(float64)-claims["iat"].(float64)) != 1800 {
		t.Errorf("exp-iat != 1800s")
	}
	got, aerr := svc.ParseAccessToken(tok)
	if aerr != nil || got != uid {
		t.Fatalf("ParseAccessToken=%v,%v want %v", got, aerr, uid)
	}
}

func TestJWTRejections(t *testing.T) {
	clock := app.NewFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	const secret = "0123456789abcdef0123456789abcdef"
	svc := newJWTTestService(secret, 30*time.Minute, clock)
	uid := uuid.New()
	tok, _, err := svc.IssueAccessToken(uid)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	// 过期：推进时钟超过 TTL。
	clock.Advance(31 * time.Minute)
	if _, aerr := svc.ParseAccessToken(tok); aerr == nil || aerr.Code != apperr.CodeAuthTokenExpired {
		t.Errorf("expired token: got %v want auth.token_expired", aerr)
	}
	clock.Advance(-31 * time.Minute)

	// 错误密钥。
	other := newJWTTestService("ffffffffffffffffffffffffffffffff", 30*time.Minute, clock)
	if _, aerr := other.ParseAccessToken(tok); aerr == nil || aerr.Code != apperr.CodeAuthTokenInvalid {
		t.Errorf("wrong secret: got %v want auth.token_invalid", aerr)
	}
	// 错误 issuer / audience。
	wrongIss := newJWTTestService(secret, 30*time.Minute, clock)
	wrongIss.cfg.JWTIssuer = "other"
	if _, aerr := wrongIss.ParseAccessToken(tok); aerr == nil || aerr.Code != apperr.CodeAuthTokenInvalid {
		t.Errorf("wrong issuer: got %v want auth.token_invalid", aerr)
	}
	wrongAud := newJWTTestService(secret, 30*time.Minute, clock)
	wrongAud.cfg.JWTAudience = "other"
	if _, aerr := wrongAud.ParseAccessToken(tok); aerr == nil || aerr.Code != apperr.CodeAuthTokenInvalid {
		t.Errorf("wrong audience: got %v want auth.token_invalid", aerr)
	}

	// alg=none 伪造。
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{"iss": "feedstock-center", "sub": uid.String(), "aud": "feedstock-api", "exp": clock.Now().Add(time.Hour).Unix(), "iat": clock.Now().Unix(), "jti": "x"})
	noneTok := header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
	if _, aerr := svc.ParseAccessToken(noneTok); aerr == nil || aerr.Code != apperr.CodeAuthTokenInvalid {
		t.Errorf("alg none: got %v want auth.token_invalid", aerr)
	}

	// 乱码、空 token。
	for _, bad := range []string{"", "not-a-jwt", "a.b.c"} {
		if _, aerr := svc.ParseAccessToken(bad); aerr == nil || aerr.Code != apperr.CodeAuthTokenInvalid {
			t.Errorf("bad token %q: got %v want auth.token_invalid", bad, aerr)
		}
	}
}

func TestOAuthRedirectURI(t *testing.T) {
	if got := OAuthRedirectURI("https://localhost:8443"); got != "https://localhost:8443/oauth/callback" {
		t.Errorf("redirect URI=%q", got)
	}
	if got := OAuthRedirectURI("https://localhost:8443/"); got != "https://localhost:8443/oauth/callback" {
		t.Errorf("trailing slash redirect URI=%q", got)
	}
}
