package center

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
)

// 本文件覆盖 连接器端点：创建（凭据只显示一次）、列表/详情的 owner/admin 范围、
// 凭据重置/撤销、心跳与在线/离线计算（注入时钟）、审计与校验。

type connectorJSON struct {
	ConnectorID       string   `json:"connector_id"`
	Name              *string  `json:"name"`
	Owner             userRefJ `json:"owner"`
	Online            bool     `json:"online"`
	FetchURL          *string  `json:"fetch_url"`
	SoftwareVersion   *string  `json:"software_version"`
	DiskCapacityBytes *int64   `json:"disk_capacity_bytes"`
	DiskUsedBytes     *int64   `json:"disk_used_bytes"`
	LastSeenAt        *string  `json:"last_seen_at"`
	CreatedAt         string   `json:"created_at"`
}

type connectorCreateJSON struct {
	Connector  connectorJSON `json:"connector"`
	Credential string        `json:"credential"`
}

func heartbeatBody(fetchURL string) map[string]any {
	return map[string]any{
		"schema_version":      "1",
		"fetch_url":           fetchURL,
		"software_version":    "0.1.0",
		"disk_capacity_bytes": 1_000_000,
		"disk_used_bytes":     250_000,
	}
}

func (h *Harness) heartbeat(credential string, body any) *Result {
	h.T.Helper()
	c := h.NewClient()
	return c.PostJSONHeaders("/api/v1/connector/heartbeat", body, map[string]string{
		"X-Feedstock-Connector-Token": credential,
	})
}

func TestConnectorLifecycleAndPermissions(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	aliceClient := h.UserClient("alice")
	bobClient := h.UserClient("bob")
	admin := h.AdminClient()

	// 创建：201；凭据只显示一次；连接器响应不含凭据/哈希。
	createRes := aliceClient.Post("/api/v1/connectors/create")
	createRes.ExpectStatus(t, http.StatusCreated)
	var created connectorCreateJSON
	createRes.Decode(t, &created)
	if created.Connector.ConnectorID == "" || created.Connector.Owner.UserID != alice.UserID.String() || created.Connector.Owner.DisplayName != "Alice" {
		t.Errorf("unexpected connector: %+v", created.Connector)
	}
	if created.Connector.Online {
		t.Error("new connector without heartbeat must be offline")
	}
	if !strings.HasPrefix(created.Credential, "fsc_") || len(created.Credential) < 40 {
		t.Errorf("unexpected connector credential: %q", created.Credential)
	}
	if raw := createRes.Text(); strings.Contains(raw, "credential_hash") {
		t.Error("connector response must not expose credential hash")
	}
	// 数据库只存哈希。
	var hash string
	if err := h.Pool.QueryRow(context.Background(), `SELECT credential_hash FROM connectors WHERE connector_id=$1`, created.Connector.ConnectorID).Scan(&hash); err != nil {
		t.Fatalf("query connector hash: %v", err)
	}
	if hash == created.Credential || hash == "" {
		t.Error("connector credential must be stored hashed")
	}

	// 列表：普通用户只看自己的；admin 看全部。
	var aliceList, bobList, adminList []connectorJSON
	aliceClient.Post("/api/v1/connectors/list").Decode(t, &aliceList)
	bobClient.Post("/api/v1/connectors/list").Decode(t, &bobList)
	admin.Post("/api/v1/connectors/list").Decode(t, &adminList)
	if len(aliceList) != 1 || len(bobList) != 0 || len(adminList) != 1 {
		t.Errorf("connector lists: alice=%d bob=%d admin=%d", len(aliceList), len(bobList), len(adminList))
	}
	// 列表不含凭据明文/哈希。
	listRes := aliceClient.Post("/api/v1/connectors/list")
	if raw := listRes.Text(); strings.Contains(raw, created.Credential) || strings.Contains(raw, "credential_hash") {
		t.Error("connector list must not expose credential")
	}

	// 详情：owner/admin 可见；其他用户 404（不泄露存在性）。
	aliceClient.Post("/api/v1/connectors/detail?connector_id="+created.Connector.ConnectorID).ExpectStatus(t, http.StatusOK)
	admin.Post("/api/v1/connectors/detail?connector_id="+created.Connector.ConnectorID).ExpectStatus(t, http.StatusOK)
	bobClient.Post("/api/v1/connectors/detail?connector_id="+created.Connector.ConnectorID).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	// 不存在 / 非法 UUID。
	aliceClient.Post("/api/v1/connectors/detail?connector_id="+uuid.NewString()).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	aliceClient.Post("/api/v1/connectors/detail?connector_id=bad").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 只有 owner/admin 可重置/撤销；其他人 404。
	bobClient.Post("/api/v1/connectors/credential/reset?connector_id="+created.Connector.ConnectorID).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	bobClient.Post("/api/v1/connectors/credential/revoke?connector_id="+created.Connector.ConnectorID).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)

	// 重置凭据：旧凭据立即失效，新凭据可用；返回新凭据一次。
	resetRes := aliceClient.Post("/api/v1/connectors/credential/reset?connector_id=" + created.Connector.ConnectorID)
	resetRes.ExpectStatus(t, http.StatusOK)
	var resetBody struct {
		ConnectorID string `json:"connector_id"`
		Credential  string `json:"credential"`
	}
	resetRes.Decode(t, &resetBody)
	if resetBody.ConnectorID != created.Connector.ConnectorID || !strings.HasPrefix(resetBody.Credential, "fsc_") || resetBody.Credential == created.Credential {
		t.Errorf("unexpected reset response: %+v", resetBody)
	}
	// 旧凭据心跳 → 401；新凭据心跳 → 204。
	h.heartbeat(created.Credential, heartbeatBody("https://localhost:9443/v1/files/content")).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeConnectorCredentialInvalid)
	h.heartbeat(resetBody.Credential, heartbeatBody("https://localhost:9443/v1/files/content")).ExpectStatus(t, http.StatusNoContent)

	// 撤销凭据（admin 执行）：撤销后 online=false，心跳/重置后旧凭据均失败。
	revokeRes := admin.Post("/api/v1/connectors/credential/revoke?connector_id=" + created.Connector.ConnectorID)
	revokeRes.ExpectStatus(t, http.StatusNoContent)
	h.heartbeat(resetBody.Credential, heartbeatBody("https://localhost:9443/v1/files/content")).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeConnectorCredentialInvalid)
	detail := admin.Post("/api/v1/connectors/detail?connector_id=" + created.Connector.ConnectorID)
	var det connectorJSON
	detail.Decode(t, &det)
	if det.Online {
		t.Error("connector with revoked credential must be offline")
	}
	var nullHash *string
	if err := h.Pool.QueryRow(context.Background(), `SELECT credential_hash FROM connectors WHERE connector_id=$1`, created.Connector.ConnectorID).Scan(&nullHash); err != nil {
		t.Fatal(err)
	}
	if nullHash != nil {
		t.Error("credential_hash must be NULL after revoke")
	}
	// 重复撤销幂等，不再写审计。
	admin.Post("/api/v1/connectors/credential/revoke?connector_id="+created.Connector.ConnectorID).ExpectStatus(t, http.StatusNoContent)

	// 用户可以拥有多个连接器；任一用户（含新建普通用户）都可创建。
	second := aliceClient.Post("/api/v1/connectors/create")
	second.ExpectStatus(t, http.StatusCreated)
	third := bobClient.Post("/api/v1/connectors/create")
	third.ExpectStatus(t, http.StatusCreated)
	var bobList2 []connectorJSON
	bobClient.Post("/api/v1/connectors/list").Decode(t, &bobList2)
	if len(bobList2) != 1 || bobList2[0].Owner.UserID != bob.UserID.String() {
		t.Errorf("bob connector list: %+v", bobList2)
	}

	// 审计：connector.create ×3、credential_reset ×1（actor alice）、credential_revoke ×1（actor admin）。
	creates := h.AuditEvents(audit.ActionConnectorCreate)
	if len(creates) != 3 {
		t.Errorf("connector.create audits=%d want 3", len(creates))
	}
	for _, ev := range creates {
		if ev.Decision != "recorded" || ev.Resource.Type != "connector" || ev.Resource.ID == "" {
			t.Errorf("unexpected connector.create audit: %+v", ev)
		}
	}
	resets := h.AuditEvents(audit.ActionConnectorCredReset)
	if len(resets) != 1 || resets[0].Actor.ID != alice.UserID.String() || resets[0].Resource.ID != created.Connector.ConnectorID {
		t.Errorf("unexpected credential_reset audit: %+v", resets)
	}
	revokes := h.AuditEvents(audit.ActionConnectorCredRevoke)
	if len(revokes) != 1 || revokes[0].Actor.ID != h.AdminUser.UserID.String() || revokes[0].Resource.ID != created.Connector.ConnectorID {
		t.Errorf("unexpected credential_revoke audit: %+v", revokes)
	}
}

func TestHeartbeatOnlineOfflineAndValidation(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	aliceClient := h.UserClient("alice")

	createRes := aliceClient.Post("/api/v1/connectors/create")
	createRes.ExpectStatus(t, http.StatusCreated)
	var created connectorCreateJSON
	createRes.Decode(t, &created)
	connID := created.Connector.ConnectorID
	cred := created.Credential

	getDetail := func() connectorJSON {
		t.Helper()
		res := aliceClient.Post("/api/v1/connectors/detail?connector_id=" + connID)
		res.ExpectStatus(t, http.StatusOK)
		var c connectorJSON
		res.Decode(t, &c)
		return c
	}
	auditBefore := countRows(t, h, `SELECT count(*) FROM audit_events`)

	// 有效心跳：204，更新元数据；不写审计。
	hbURL := "https://localhost:9443/v1/files/content"
	hbRes := h.heartbeat(cred, map[string]any{
		"schema_version":      "1",
		"fetch_url":           hbURL,
		"software_version":    "0.1.0",
		"disk_capacity_bytes": 1000000,
		"disk_used_bytes":     250000,
	})
	hbRes.ExpectStatus(t, http.StatusNoContent)
	det := getDetail()
	if !det.Online {
		t.Error("connector should be online right after heartbeat")
	}
	if det.FetchURL == nil || *det.FetchURL != hbURL {
		t.Errorf("fetch_url=%v want %s", det.FetchURL, hbURL)
	}
	if det.SoftwareVersion == nil || *det.SoftwareVersion != "0.1.0" {
		t.Errorf("software_version=%v", det.SoftwareVersion)
	}
	if det.DiskCapacityBytes == nil || *det.DiskCapacityBytes != 1000000 || det.DiskUsedBytes == nil || *det.DiskUsedBytes != 250000 {
		t.Errorf("disk fields: cap=%v used=%v", det.DiskCapacityBytes, det.DiskUsedBytes)
	}
	if det.LastSeenAt == nil || *det.LastSeenAt == "" {
		t.Error("last_seen_at missing after heartbeat")
	}
	if det.Owner.UserID != alice.UserID.String() {
		t.Errorf("owner=%+v", det.Owner)
	}
	if n := countRows(t, h, `SELECT count(*) FROM audit_events`); n != auditBefore {
		t.Errorf("heartbeat must not write audit events: before=%d after=%d", auditBefore, n)
	}

	// 在线边界：59s 仍在线；61s 离线；再次心跳恢复在线。
	h.Advance(59 * time.Second)
	if !getDetail().Online {
		t.Error("connector should still be online at 59s after heartbeat")
	}
	h.Advance(2 * time.Second)
	if getDetail().Online {
		t.Error("connector should be offline at 61s after heartbeat")
	}
	h.heartbeat(cred, heartbeatBody(hbURL)).ExpectStatus(t, http.StatusNoContent)
	if !getDetail().Online {
		t.Error("connector should be online after new heartbeat")
	}

	// 认证：缺失/错误凭据 → 401 connector.credential_invalid。
	h.heartbeat("", heartbeatBody(hbURL)).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeConnectorCredentialInvalid)
	h.heartbeat("fsc_"+strings.Repeat("x", 43), heartbeatBody(hbURL)).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeConnectorCredentialInvalid)
	// 连接器凭据不能当用户 Bearer（也不能单独访问用户 API）。
	credAsUser := h.NewClient()
	credAsUser.Token = cred
	credAsUser.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	// 用户 JWT 不能当连接器凭据。
	u := h.NewClient()
	u.PostJSONHeaders("/api/v1/connector/heartbeat", heartbeatBody(hbURL), map[string]string{
		"X-Feedstock-Connector-Token": aliceClient.Token,
	}).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeConnectorCredentialInvalid)
	// 仅带连接器凭据头访问用户 API → 401 login_required。
	onlyConn := h.NewClient()
	onlyConn.PostHeaders("/api/v1/connectors/list", map[string]string{"X-Feedstock-Connector-Token": cred}).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 字段校验：未知字段、版本、fetch_url、必填、负数、类型错误。
	h.heartbeat(cred, map[string]any{
		"schema_version": "1", "fetch_url": hbURL, "software_version": "0.1.0",
		"disk_capacity_bytes": 1, "disk_used_bytes": 1, "extra": true,
	}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	badVer := heartbeatBody(hbURL)
	badVer["schema_version"] = "2"
	h.heartbeat(cred, badVer).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeVersionUnsupported)
	noVer := heartbeatBody(hbURL)
	delete(noVer, "schema_version")
	h.heartbeat(cred, noVer).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeVersionUnsupported)
	badURL := heartbeatBody("http://localhost:9443/v1/files/content")
	p := h.heartbeat(cred, badURL).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if len(p.Errors) == 0 || p.Errors[0].Field != "fetch_url" {
		t.Errorf("http fetch_url errors=%+v want field fetch_url", p.Errors)
	}
	noURL := heartbeatBody(hbURL)
	delete(noURL, "fetch_url")
	h.heartbeat(cred, noURL).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	emptySV := heartbeatBody(hbURL)
	emptySV["software_version"] = ""
	h.heartbeat(cred, emptySV).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	negDisk := heartbeatBody(hbURL)
	negDisk["disk_capacity_bytes"] = -1
	h.heartbeat(cred, negDisk).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	noDisk := heartbeatBody(hbURL)
	delete(noDisk, "disk_used_bytes")
	h.heartbeat(cred, noDisk).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	wrongType := heartbeatBody(hbURL)
	wrongType["disk_capacity_bytes"] = "lots"
	h.heartbeat(cred, wrongType).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 重置凭据后：last_seen 保留 → 仍显示 online；旧凭据失效、新凭据可心跳。
	h.Advance(10 * time.Second)
	h.heartbeat(cred, heartbeatBody(hbURL)).ExpectStatus(t, http.StatusNoContent)
	resetRes := aliceClient.Post("/api/v1/connectors/credential/reset?connector_id=" + connID)
	resetRes.ExpectStatus(t, http.StatusOK)
	var resetBody struct {
		Credential string `json:"credential"`
	}
	resetRes.Decode(t, &resetBody)
	if !getDetail().Online {
		t.Error("connector should remain online after credential reset while last_seen is recent")
	}
	h.heartbeat(cred, heartbeatBody(hbURL)).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeConnectorCredentialInvalid)
	h.heartbeat(resetBody.Credential, heartbeatBody(hbURL)).ExpectStatus(t, http.StatusNoContent)
	// 新凭据心跳后，超过 60s 离线。
	h.Advance(61 * time.Second)
	if getDetail().Online {
		t.Error("connector should be offline 61s after last heartbeat")
	}
	// 撤销凭据后旧凭据立即失效，且 online=false。
	aliceClient.Post("/api/v1/connectors/credential/revoke?connector_id="+connID).ExpectStatus(t, http.StatusNoContent)
	h.heartbeat(resetBody.Credential, heartbeatBody(hbURL)).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeConnectorCredentialInvalid)
	if getDetail().Online {
		t.Error("connector must be offline after credential revoke")
	}
}
