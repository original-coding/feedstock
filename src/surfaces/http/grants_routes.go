package http

import "net/http"

// registerGrantRoutes 是 T06 的注入点：/grants/list、/grants/create、/grants/approve、
// /grants/reject、/grants/revoke 由 T06 在本函数中注册。T04 保持空实现，不删本函数。
func registerGrantRoutes(mux *http.ServeMux, s *Server) {
	_ = mux
	_ = s
}
