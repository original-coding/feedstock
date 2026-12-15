package http

import "net/http"

// registerTicketRoutes 注册 T06 取数端点：
//   - POST /files/fetch-ticket：用户认证（JWT/PAT/session），签发一次性 ticket；
//   - POST /connector/tickets/redeem：仅连接器凭据（X-Feedstock-Connector-Token）。
func registerTicketRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/files/fetch-ticket", s.handleFetchTicket)
	mux.HandleFunc("POST "+APIPrefix+"/connector/tickets/redeem", s.handleTicketRedeem)
}
