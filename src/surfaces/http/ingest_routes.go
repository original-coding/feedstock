package http

import "net/http"

// registerIngestRoutes 注册 T05 的连接器接入路由：POST /connector/ingest。
// 需要连接器凭据（X-Feedstock-Connector-Token）+ 用户 PAT/JWT（Authorization: Bearer）；
// handler 实现见 ingest_handlers.go。
func registerIngestRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/connector/ingest", s.handleConnectorIngest)
}
