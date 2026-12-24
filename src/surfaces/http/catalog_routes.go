package http

import "net/http"

// registerCatalogRoutes 注册 的目录与检索路由：
// /projects/detail、/projects/update、/files/update、/search。
// handler 实现见 catalog_handlers.go / search_handlers.go。
func registerCatalogRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/projects/detail", s.handleProjectDetail)
	mux.HandleFunc("POST "+APIPrefix+"/projects/update", s.handleProjectUpdate)
	mux.HandleFunc("POST "+APIPrefix+"/projects/delete", s.handleProjectDelete)
	mux.HandleFunc("POST "+APIPrefix+"/files/update", s.handleFileUpdate)
	mux.HandleFunc("POST "+APIPrefix+"/search", s.handleSearch)
}
