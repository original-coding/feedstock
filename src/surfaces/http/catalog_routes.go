package http

import "net/http"

// registerCatalogRoutes 是 T05 的注入点：/projects/detail、/projects/update、
// /files/update、/search 等路由由 T05 在本函数中注册（可拆到 catalog_handlers.go 等
// 同包新文件）。T04 保持空实现，不删本函数。
func registerCatalogRoutes(mux *http.ServeMux, s *Server) {
	_ = mux
	_ = s
}
