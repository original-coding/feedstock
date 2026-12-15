package http

import "net/http"

// registerTicketRoutes 是 T06 的注入点：/files/fetch-ticket、/connector/tickets/redeem
// 由 T06 在本函数中注册。T04 保持空实现，不删本函数。
func registerTicketRoutes(mux *http.ServeMux, s *Server) {
	_ = mux
	_ = s
}
