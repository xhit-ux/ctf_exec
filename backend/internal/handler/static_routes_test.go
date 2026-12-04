package handler

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPublicStaticRoutes(t *testing.T) {
	router := gin.New()
	RegisterPublicStaticRoutes(router, filepath.Join("..", "..", "..", "static"))

	for _, test := range []struct {
		path string
		want int
	}{
		{"/static/avatars/.gitkeep", http.StatusOK},
		{"/static/covers/.gitkeep", http.StatusOK},
		{"/static/avatars/missing.png", http.StatusNotFound},
		{"/static/attachments/web/.gitignore", http.StatusNotFound},
		{"/static/images/.gitignore", http.StatusNotFound},
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(method, test.path, nil))
			if response.Code != test.want {
				t.Errorf("%s %s 返回 HTTP %d，预期 %d", method, test.path, response.Code, test.want)
			}
			if method == http.MethodHead && response.Code == http.StatusOK && response.Body.Len() != 0 {
				t.Errorf("HEAD %s 返回了正文", test.path)
			}
		}
	}
}
