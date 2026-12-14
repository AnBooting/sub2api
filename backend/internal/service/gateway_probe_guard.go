package service

import (
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/tidwall/gjson"
)

// IsGatewayProbe matches single-turn text, never a substring or just the last turn.
// The guard is for short connectivity checks; avoid copying large histories or media.
func IsGatewayProbe(cfg *config.Config, protocol string, body []byte) bool {
	if cfg == nil || !cfg.Gateway.ProbeGuard.Enabled || len(body) > 32<<10 || !gjson.ValidBytes(body) {
		return false
	}
	guard := cfg.Gateway.ProbeGuard
	root := gjson.ParseBytes(body)
	var input, limit gjson.Result
	switch protocol {
	case ContentModerationProtocolOpenAIChat, ContentModerationProtocolAnthropicMessages:
		input, limit = root.Get("messages"), root.Get("max_tokens")
	case ContentModerationProtocolOpenAIResponses:
		input, limit = root.Get("input"), root.Get("max_output_tokens")
	case ContentModerationProtocolGemini:
		input, limit = root.Get("contents"), root.Get("generationConfig.maxOutputTokens")
	default:
		return false
	}
	text := singleProbeText(input, protocol)
	if text == "" {
		return false
	}
	if protocol == ContentModerationProtocolGemini && (geminiRequestAsksForImageOutput(body) || geminiHasOutputFormat(root)) {
		return false
	}
	for _, key := range []string{"tools", "functions", "tool_choice", "previous_response_id", "conversation", "prompt", "context_management", "cachedContent", "cached_content", "systemInstruction", "system_instruction", "attachments", "response_format", "text.format", "output_config.format", "output_format"} {
		if probeOptionSet(root.Get(key)) {
			return false
		}
	}
	instructions, system := root.Get("instructions"), root.Get("system")
	if guard.ChannelChallenge && limit.Type == gjson.Number && limit.Float() == monitorChallengeMaxTokens && !system.Exists() && isMonitorChallenge(text) {
		if protocol == ContentModerationProtocolOpenAIResponses {
			return instructions.Str == monitorResponseInstructions
		}
		return !instructions.Exists()
	}
	// Only the exact built-in account-test envelopes may carry nonempty instructions.
	if instructions.Type != gjson.Null && !(instructions.Type == gjson.String && strings.TrimSpace(instructions.Str) == "") {
		if protocol != ContentModerationProtocolOpenAIResponses || instructions.Str != openai.DefaultInstructions || !root.Get("stream").Bool() || input.Get("0.content.0.type").Str != "input_text" {
			return false
		}
	}
	if system.Type != gjson.Null && !(system.Type == gjson.String && strings.TrimSpace(system.Str) == "") {
		if protocol != ContentModerationProtocolAnthropicMessages || !system.IsArray() || system.Get("1").Exists() || system.Get("0.text").Str != claudeCodeSystemPrompt || system.Get("0.cache_control.type").Str != "ephemeral" || input.Get("0.content.0.cache_control.type").Str != "ephemeral" || !root.Get("stream").Bool() || limit.Int() != 1024 || root.Get("metadata.user_id").Str == "" {
			return false
		}
	}
	text = normalizeProbeText(text)
	if text == "" {
		return false
	}
	for _, keyword := range guard.Keywords {
		if strings.EqualFold(text, normalizeProbeText(keyword)) {
			return true
		}
	}
	return false
}

func probeOptionSet(v gjson.Result) bool {
	return v.Type != gjson.Null && !(v.IsArray() && !v.Get("0").Exists()) && !(v.Type == gjson.String && v.Str == "")
}

// Gemini accepts either spelling at each level. A MIME type alone can request
// JSON or an enum without a schema. Keep other explicit modalities out of text probes.
func geminiHasOutputFormat(root gjson.Result) bool {
	for _, key := range []string{"generationConfig", "generation_config"} {
		cfg := root.Get(key)
		if !cfg.IsObject() {
			continue
		}
		for _, field := range []string{"responseSchema", "response_schema", "responseJsonSchema", "response_json_schema", "responseModalities", "response_modalities"} {
			if probeOptionSet(cfg.Get(field)) {
				return true
			}
		}
		for _, field := range []string{"responseMimeType", "response_mime_type"} {
			if mime := strings.TrimSpace(cfg.Get(field).Str); mime != "" && !strings.EqualFold(mime, "text/plain") {
				return true
			}
		}
	}
	return false
}

func normalizeProbeText(s string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), ".,!?。，！？"))
}

func singleProbeText(input gjson.Result, protocol string) string {
	if protocol == ContentModerationProtocolOpenAIResponses && input.Type == gjson.String {
		return input.Str
	}
	if !input.IsArray() || input.Get("1").Exists() {
		return ""
	}
	msg := input.Get("0")
	if !msg.IsObject() {
		return ""
	}
	if kind := msg.Get("type"); kind.Exists() && kind.Str != "message" {
		return ""
	}
	gemini := protocol == ContentModerationProtocolGemini
	if role := msg.Get("role"); role.Str != "user" && !(gemini && !role.Exists()) {
		return ""
	}
	for _, key := range []string{"tool_calls", "tool_call_id", "function_call", "attachments", "audio", "images", "files"} {
		if msg.Get(key).Type != gjson.Null {
			return ""
		}
	}
	content := msg.Get("content")
	if gemini {
		content = msg.Get("parts")
	} else if content.Type == gjson.String {
		return content.Str
	}
	if !content.IsArray() || content.Get("1").Exists() {
		return ""
	}
	part := content.Get("0")
	if gemini {
		if !part.IsObject() || len(part.Map()) != 1 {
			return ""
		}
	} else if typ := part.Get("type").Str; typ != "text" && typ != "input_text" {
		return ""
	}
	return part.Get("text").Str
}

// Reuse the generator format, then compare the entire canonical string: Sscanf alone
// would also accept extra prose, different whitespace and out-of-range operands.
func isMonitorChallenge(text string) bool {
	if !strings.HasPrefix(text, "Calculate and respond with ONLY") || len(text) > 256 {
		return false
	}
	var left, right int
	var op string
	if n, err := fmt.Sscanf(text, monitorChallengePromptTemplate, &left, &op, &right); err != nil || n != 3 {
		return false
	}
	if left < monitorChallengeMin || left > monitorChallengeMax || right < monitorChallengeMin || right > monitorChallengeMax {
		return false
	}
	return (op == "+" || op == "-" && left >= right) && text == fmt.Sprintf(monitorChallengePromptTemplate, left, op, right)
}
