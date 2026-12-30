package http

import "net/http"

// registerGrantRoutes 注册 授权端点：列表、候选人、创建、批准、拒绝、撤销。
// 全部要求用户认证（JWT/PAT/session）；可见性/原文/管理权限由 src/core/policy 裁决。
func registerGrantRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/grants/list", s.handleGrantsList)
	mux.HandleFunc("POST "+APIPrefix+"/grants/subject-candidates", s.handleGrantSubjectCandidates)
	mux.HandleFunc("POST "+APIPrefix+"/grants/create", s.handleGrantCreate)
	mux.HandleFunc("POST "+APIPrefix+"/grants/approve", s.handleGrantApprove)
	mux.HandleFunc("POST "+APIPrefix+"/grants/reject", s.handleGrantReject)
	mux.HandleFunc("POST "+APIPrefix+"/grants/revoke", s.handleGrantRevoke)
}
