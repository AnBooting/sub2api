package handler

import (
	"database/sql"
	"errors"
	"log/slog"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func cyberReply(c *gin.Context, data any, err error) {
	c.Header("Cache-Control", "private, no-store")
	switch {
	case err == nil:
		response.Success(c, data)
	case errors.Is(err, sql.ErrNoRows):
		response.NotFound(c, "事件不存在")
	case errors.Is(err, service.ErrCyberConflict):
		response.Error(c, 409, service.ErrCyberConflict.Error())
	case errors.Is(err, service.ErrCyberEvidence):
		response.BadRequest(c, service.ErrCyberEvidence.Error())
	case errors.Is(err, service.ErrCyberInput), errors.Is(err, service.ErrCyberKey), errors.Is(err, service.ErrCyberFunds):
		response.BadRequest(c, err.Error())
	default:
		slog.Error("cyber admin request failed", "error", err)
		response.InternalError(c, "Cyber 安全事件操作失败")
	}
}
func (h *APIKeyHandler) CyberSettings(c *gin.Context) {
	ctx := c.Request.Context()
	s := h.apiKeyService.Cyber
	if c.Request.Method == "PUT" {
		var v service.CyberSettings
		if err := c.ShouldBindJSON(&v); err != nil {
			response.BadRequest(c, "配置格式错误")
			return
		}
		if err := s.Configure(ctx, v); err != nil {
			cyberReply(c, nil, err)
			return
		}
	}
	v, err := s.Settings(ctx)
	cyberReply(c, v, err)
}
func (h *APIKeyHandler) CyberEvents(c *gin.Context) {
	var f service.CyberFilter
	if err := c.ShouldBindQuery(&f); err != nil {
		response.BadRequest(c, "筛选条件错误")
		return
	}
	page, size := response.ParsePagination(c)
	v, err := h.apiKeyService.Cyber.List(c.Request.Context(), f, page, size)
	cyberReply(c, v, err)
}
func (h *APIKeyHandler) CyberEvent(c *gin.Context) {
	actor, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "请先登录")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "事件编号无效")
		return
	}
	ctx := c.Request.Context()
	s := h.apiKeyService.Cyber
	if c.Request.Method == "POST" {
		var d service.CyberDecision
		if err := c.ShouldBindJSON(&d); err != nil {
			response.BadRequest(c, "处置参数错误")
			return
		}
		cyberReply(c, nil, s.Decide(ctx, id, actor.UserID, d))
		return
	}
	v, err := s.Detail(ctx, id, actor.UserID)
	cyberReply(c, v, err)
}
