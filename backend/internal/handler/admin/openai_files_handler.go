package admin

import (
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// OpenAIFilesHandler 管理 OpenAI Files 中继的运行时限制，并提供本实例的负载数据。
type OpenAIFilesHandler struct {
	settings *service.SettingService
	gateway  *service.OpenAIGatewayService
}

func NewOpenAIFilesHandler(settings *service.SettingService, gateway *service.OpenAIGatewayService) *OpenAIFilesHandler {
	return &OpenAIFilesHandler{settings: settings, gateway: gateway}
}

type openAIFilesSettingsResponse struct {
	Settings map[string]service.OpenAIFilesSettingField `json:"settings"`
	Load     service.OpenAIFilesLoadStats               `json:"load"`
}

// GetSettings 处理 GET /api/v1/admin/settings/openai-files
func (h *OpenAIFilesHandler) GetSettings(c *gin.Context) {
	fields, err := h.settings.DescribeOpenAIFilesSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, openAIFilesSettingsResponse{Settings: fields, Load: h.gateway.OpenAIFilesLoadStats()})
}

// UpdateSettings 处理 PUT /api/v1/admin/settings/openai-files。
// 请求体是字段到值的对象：未出现的字段不变，null 恢复默认值。
func (h *OpenAIFilesHandler) UpdateSettings(c *gin.Context) {
	var patch map[string]json.RawMessage
	if err := c.ShouldBindJSON(&patch); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := h.settings.UpdateOpenAIFilesSettings(c.Request.Context(), patch); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.GetSettings(c)
}
