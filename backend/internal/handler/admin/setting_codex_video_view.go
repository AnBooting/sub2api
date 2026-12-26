package admin

import (
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

type codexVideoViewSettingsResponse struct {
	Settings map[string]service.CodexVideoViewSettingField `json:"settings"`
	Load     service.CodexVideoViewLoad                    `json:"load"`
	Direct   service.CodexVideoDirectStatus                `json:"direct_upload"`
}

// GetCodexVideoViewSettings 返回 video_view 的运行时限制与本实例的负载数据
// GET /api/v1/admin/settings/codex-video-view
func (h *SettingHandler) GetCodexVideoViewSettings(c *gin.Context) {
	fields, err := h.settingService.DescribeCodexVideoViewSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, codexVideoViewSettingsResponse{
		Settings: fields, Load: h.settingService.CodexVideoViewLoad(), Direct: h.settingService.CodexVideoDirectStatus(c.Request.Context()),
	})
}

// UpdateCodexVideoViewSettings 部分更新：请求体是字段到值的对象，未出现的字段不变，null 恢复默认值
// PUT /api/v1/admin/settings/codex-video-view
func (h *SettingHandler) UpdateCodexVideoViewSettings(c *gin.Context) {
	var patch map[string]json.RawMessage
	if err := c.ShouldBindJSON(&patch); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := h.settingService.UpdateCodexVideoViewSettings(c.Request.Context(), patch); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.GetCodexVideoViewSettings(c)
}
