package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
)

// 托管工具返回的画面由网关加入请求，入口处的内容审核看不到它们，因此在发往上游之前交给现有的图片审核。
// 声音不审核：现有审核接口只支持文本与图片。

const (
	codexVideoModerationKey     = "openai_codex_video_moderation"
	codexVideoBlockedTTLSeconds = 86400
)

type codexVideoModeration struct {
	service *ContentModerationService
	input   ContentModerationCheckInput
}

// SetCodexVideoModeration 由处理器在入口审核处调用，记录本次请求的审核身份。请求中没有待还原的视频时
// 不做任何事。
func SetCodexVideoModeration(c *gin.Context, moderation *ContentModerationService, input func() ContentModerationCheckInput) {
	if c == nil || moderation == nil || codexVideoHistoryFromContext(c) == nil {
		return
	}
	identity := input()
	identity.Body, identity.Protocol = nil, ContentModerationProtocolOpenAIResponses
	c.Set(codexVideoModerationKey, &codexVideoModeration{service: moderation, input: identity})
}

func (r *codexVideoRestorer) moderation() *codexVideoModeration {
	value, _ := r.c.Get(codexVideoModerationKey)
	moderation, _ := value.(*codexVideoModeration)
	return moderation
}

// moderationScope 区分适用不同审核规则的结果；审核设置改变后，之前缓存的结果不再使用。
func (r *codexVideoRestorer) moderationScope(ctx context.Context) string {
	moderation := r.moderation()
	if moderation == nil {
		return "-"
	}
	rules := "-"
	if snapshot, err := moderation.service.loadRuntimeSnapshot(ctx); err == nil {
		rules = fmt.Sprintf("%t:%x", snapshot.riskControlEnabled, snapshot.configDigest[:8])
	}
	return fmt.Sprintf("%d:%s:%s", contentModerationLogGroupID(moderation.input.GroupID), moderation.input.Model, rules)
}

func (r *codexVideoRestorer) moderate(ctx context.Context, step *codexVideoStep) error {
	moderation := r.moderation()
	if moderation == nil {
		return nil
	}
	frames := make([]string, 0, step.result.frames)
	for _, part := range step.result.parts {
		if part.Type == "input_image" {
			frames = append(frames, part.ImageURL)
		}
	}
	input := moderation.input
	input.AccountID = r.account.ID
	decision := moderation.service.checkVideoFrames(ctx, input, frames)
	if decision == nil || !decision.Blocked {
		return ctx.Err()
	}
	r.state.reject("content_moderation")
	message := "the video was withheld by the content policy"
	if text := strings.TrimSpace(decision.Message); text != "" {
		message += ": " + text
	}
	return &codexVideoError{message: message, blocked: true}
}

// checkVideoFrames 用现有的 Check 审核视频画面。Check 对一次请求的多张图片只随机抽检一张，因此在前置拦截
// 模式下逐帧调用，遇到第一处命中即停止；其他模式是异步记录，逐帧提交会让一个视频计为多次违规并可能触发
// 自动封号，所以保持现有的一次抽检。
func (s *ContentModerationService) checkVideoFrames(ctx context.Context, input ContentModerationCheckInput, frames []string) *ContentModerationDecision {
	if s == nil || s.settingRepo == nil || len(frames) == 0 {
		return nil
	}
	snapshot, err := s.loadRuntimeSnapshot(ctx)
	if err != nil {
		return nil // 与 Check 一致：配置读取失败时放行
	}
	batches := [][]string{frames}
	if snapshot.config != nil && snapshot.config.Mode == ContentModerationModePreBlock {
		batches = batches[:0]
		for i := range frames {
			batches = append(batches, frames[i:i+1])
		}
	}
	for _, batch := range batches {
		content := make([]map[string]string, 0, len(batch))
		for _, frame := range batch {
			content = append(content, map[string]string{"type": "input_image", "image_url": frame})
		}
		input.Body, err = json.Marshal(map[string]any{"input": []any{map[string]any{"type": "message", "role": "user", "content": content}}})
		if err != nil {
			return nil
		}
		decision, err := s.Check(ctx, input)
		if err != nil {
			return nil
		}
		if decision != nil && decision.Flagged {
			return decision
		}
	}
	return nil
}
