package service

import (
	"regexp"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/tidwall/gjson"
)

var monitorProbePattern = regexp.MustCompile(`^` + strings.NewReplacer(`%d`, `(?:[1-9]|[1-4][0-9]|50)`, `%s`, `[+\-]`).Replace(regexp.QuoteMeta(monitorChallengePromptTemplate)) + `$`)

// IsUsageProbe matches single-turn health checks, not the forwarding client's identity.
func IsUsageProbe(body []byte) bool {
	r := gjson.ParseBytes(body)
	var envelope string
	var payload, system, instructions, geminiSystem gjson.Result
	contextFree := true
	r.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "input", "messages", "contents":
			contextFree = envelope == ""
			envelope = k.Str
			payload = v
		case "system":
			system = v
		case "instructions":
			instructions = v
		case "systemInstruction":
			geminiSystem = v
		case "previous_response_id", "conversation", "conversation_id", "cachedContent", "cached_content", "context", "prompt", "tools", "functions", "tool_choice", "system_instruction":
			contextFree = v.Type == gjson.Null || v.Raw == "[]" || (v.Type == gjson.String && v.Str == "")
		}
		return contextFree
	})
	if !contextFree || envelope == "" {
		return false
	}
	var text string
	if envelope == "input" && payload.Type == gjson.String {
		text = payload.Str
	} else {
		if !payload.IsArray() {
			return false
		}
		m := payload.Get("0")
		if second := payload.Get("1"); second.Exists() {
			// Sub2API compact tests have one message plus a trigger, not a second turn.
			return envelope == "input" && !system.Exists() && !geminiSystem.Exists() &&
				instructions.Str == "You are a helpful coding assistant." && r.Get("stream").Bool() &&
				m.Get("type").Str == "message" && m.Get("role").Str == "user" && m.Get("content").Str == "Respond with OK." &&
				second.Get("type").Str == "compaction_trigger" && !payload.Get("2").Exists()
		}
		if m.Get("role").Str != "user" && !(envelope == "contents" && !m.Get("role").Exists()) {
			return false
		}
		if m.Get("tool_calls").Exists() || m.Get("function_call").Exists() {
			return false
		}
		content := m.Get("content")
		if envelope == "contents" {
			content = m.Get("parts")
		}
		if content.Type == gjson.String {
			text = content.Str
		} else {
			if !content.IsArray() || content.Get("1").Exists() {
				return false
			}
			part := content.Get("0")
			if envelope == "contents" {
				if len(part.Map()) != 1 {
					return false
				}
			} else if kind := part.Get("type").Str; kind != "text" && kind != "input_text" {
				return false
			}
			text = part.Get("text").Str
		}
	}
	// The account-test templates intentionally supply these specific system prompts.
	if system.Exists() && system.Type != gjson.Null && system.Raw != "[]" && system.Raw != `""` {
		return envelope == "messages" && text == "hi" && !instructions.Exists() && !geminiSystem.Exists() &&
			system.Get("0.text").Str == claudeCodeSystemPrompt && !system.Get("1").Exists() &&
			system.Get("0.cache_control.type").Str == "ephemeral" &&
			payload.Get("0.content.0.cache_control.type").Str == "ephemeral" &&
			r.Get("max_tokens").Int() == 1024 && r.Get("stream").Bool() && r.Get("metadata.user_id").Str != ""
	}
	if geminiSystem.Exists() {
		return envelope == "contents" && text == "hi" && !instructions.Exists() &&
			payload.Get("0.role").Str == "user" && geminiSystem.Get("parts.0.text").Str == "You are a helpful AI assistant." && !geminiSystem.Get("parts.1").Exists()
	}
	if instructions.Exists() && instructions.Type != gjson.Null && instructions.Raw != `""` {
		if envelope != "input" {
			return false
		}
		switch instructions.Str {
		case openai.DefaultInstructions:
			return text == "hi" && payload.Get("0.content.0.type").Str == "input_text" && r.Get("stream").Bool()
		case "You are a channel health-check endpoint. Answer the arithmetic challenge exactly and briefly.":
			return r.Get("max_output_tokens").Int() == monitorChallengeMaxTokens && monitorProbePattern.MatchString(text)
		default:
			return false
		}
	}
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "hi", "hello", "你好", "ping":
		return true
	}
	return monitorProbePattern.MatchString(text) &&
		(r.Get("max_tokens").Int() == monitorChallengeMaxTokens || r.Get("generationConfig.maxOutputTokens").Int() == monitorChallengeMaxTokens)
}
