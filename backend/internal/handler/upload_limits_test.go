package handler

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParseUploadFormBoundsWholeRequest(t *testing.T) {
	const maxFileBytes = 2 << 20
	router := gin.New()
	router.POST("/upload", func(c *gin.Context) {
		if parseUploadForm(c, maxFileBytes) {
			c.Status(http.StatusNoContent)
		}
	})
	for _, test := range []struct {
		name    string
		fields  int
		chunked bool
		status  int
	}{
		{"valid", 1, false, http.StatusNoContent},
		{"with_length", 4, false, http.StatusRequestEntityTooLarge},
		{"chunked", 4, true, http.StatusRequestEntityTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			var body bytes.Buffer
			multi := multipart.NewWriter(&body)
			for range test.fields {
				if err := multi.WriteField("description", strings.Repeat("A", 1<<20)); err != nil {
					t.Fatal(err)
				}
			}
			if err := multi.Close(); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/upload", &body)
			request.Header.Set("Content-Type", multi.FormDataContentType())
			if test.chunked {
				request.ContentLength = -1
			}
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != test.status {
				t.Fatalf("收到 HTTP %d，预期 %d", recorder.Code, test.status)
			}
		})
	}
}
