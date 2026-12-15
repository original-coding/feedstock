package http

import "net/http"

// registerIngestRoutes 是 T05 的注入点：/connector/ingest 由 T05 在本函数中注册。
// T04 保持空实现，不删本函数。
func registerIngestRoutes(mux *http.ServeMux, s *Server) {
	_ = mux
	_ = s
}
