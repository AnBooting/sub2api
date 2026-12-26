package server

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// withCodexVideoUploadLimit 让 video_view 的直传使用自己的请求体上限：它流式转发，不在内存中缓冲。其他请求仍
// 交给 limited。具体大小由管理员设置决定，在读取请求体之前按 Content-Length 检查。
func withCodexVideoUploadLimit(limited, router http.Handler) http.Handler {
	upload := http.MaxBytesHandler(router, config.CodexVideoDirectHardMaxBytes)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == service.CodexVideoUploadPath {
			upload.ServeHTTP(w, r)
			return
		}
		limited.ServeHTTP(w, r)
	})
}
