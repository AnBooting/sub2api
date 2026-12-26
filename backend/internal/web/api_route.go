package web

import "github.com/gin-gonic/gin"

const apiRouteContextKey = "web_api_route"

// MarkAPIRoute 声明当前请求由 API 处理，内嵌前端不接管。用于是否属于 API 要在运行时决定的路径。
func MarkAPIRoute(c *gin.Context) { c.Set(apiRouteContextKey, true) }
