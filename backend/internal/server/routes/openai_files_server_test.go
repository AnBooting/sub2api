//go:build unit

package routes_test

import (
	"github.com/Wei-Shaw/sub2api/internal/server"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
)

// server 包依赖 routes，只有外部测试包能把真实的 HTTP 服务器交给 routes 的测试。
func init() { routes.OpenAIFilesTestHTTPServer = server.ProvideHTTPServer }
