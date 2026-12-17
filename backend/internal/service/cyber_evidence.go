package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

const CyberCacheKey = "cyber_cache_turns"
const cyberOutputKey = "cyber_terminal_output"

type CyberMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
type cyberTranscript struct {
	Messages []CyberMessage `json:"messages"`
	Partial  bool           `json:"partial"`
	Error    string         `json:"error,omitempty"`
	Latest   int            `json:"latest"`
}

// Only collect message fields. Never copy headers, raw request objects, attachments
// or reasoning items. Tool payloads can themselves contain serialized credentials.
var cyberCredentials = regexp.MustCompile(`(?im)\bBearer\s+[a-z0-9._~+/=-]+|data:[^,\s]*;base64,[a-z0-9+/=]+|(?:authorization|(?:set-)?cookie)\s*[:=][^\r\n]*|["']?\b(?:x[-_])?(?:api[-_]?key|password|passwd|token|(?:access|refresh|id|session)[-_]?token|secret|client[-_]?secret|private[-_]?key|cookie|authorization)["']?\s*[:=]\s*(?:"(?:\\.|[^"\\])*"|'[^']*'|[^,;\s}]+)|-----BEGIN [^-]*PRIVATE KEY-----[\s\S]*?-----END [^-]*PRIVATE KEY-----`)

func cyberRedact(text string) string {
	return redactContentModerationSecrets(cyberCredentials.ReplaceAllString(text, "[已脱敏]"))
}

// A gateway-generated UUID is a useful lookup key rather than a user secret.
func cyberReference(k *APIKey, value string) string {
	if _, err := uuid.Parse(value); err == nil && value != k.Key {
		return value
	}
	return cyberRedactKey(k, value)
}

func cyberRedactKey(k *APIKey, text string) string {
	if k.Key != "" {
		text = strings.ReplaceAll(text, k.Key, "[已脱敏]")
	}
	return cyberRedact(text)
}

func cyberMessages(seq gjson.Result, role string) []CyberMessage {
	var msgs []CyberMessage
	add := func(role, text string) {
		if strings.TrimSpace(text) != "" {
			msgs = append(msgs, CyberMessage{role, text})
		}
	}
	if seq.Type == gjson.String {
		add(role, seq.String())
		return msgs
	}
	for _, item := range seq.Array() {
		r := item.Get("role").String()
		if r == "" {
			r = role
		}
		switch r {
		case "user", "assistant", "developer", "system", "tool", "function":
		default:
			continue
		}
		switch item.Get("type").String() {
		case "function_call", "tool_use", "custom_tool_call":
			add("tool", item.Get("name").String()+" "+item.Get("arguments").String()+item.Get("input").String())
			continue
		case "function_call_output", "custom_tool_call_output":
			msgs = append(msgs, cyberMessages(item.Get("output"), "tool")...)
			continue
		case "input_image", "image", "input_file", "file", "image_url", "input_audio", "audio", "file_data":
			add(r, "[附件已省略]")
			continue
		case "text", "input_text", "output_text":
			add(r, item.Get("text").String())
			continue
		case "tool_result":
			r = "tool"
		case "message", "":
		default:
			continue
		}
		if item.Type == gjson.String {
			add(r, item.String())
			continue
		}
		content := item.Get("content")
		if content.IsArray() {
			msgs = append(msgs, cyberMessages(content, r)...)
		} else if content.Type == gjson.String {
			add(r, content.String())
		}
		for _, tool := range item.Get("tool_calls").Array() {
			add("tool", tool.Get("function.name").String()+" "+tool.Get("function.arguments").String())
		}
	}
	return msgs
}

func cyberTurnKey(k *APIKey, id string) string {
	return fmt.Sprintf("cyber:turn:%d:%d:%x", k.UserID, k.ID, sha256.Sum256([]byte(id)))
}

func (s *CyberCenter) transcript(ctx context.Context, cache bool, k *APIKey, body []byte) cyberTranscript {
	root := openAIRequestPayloadView(body)
	t := cyberTranscript{Latest: -1}
	if prev := root.Get("previous_response_id").String(); prev != "" {
		t.Partial = true
		if cache {
			readCtx, cancel := context.WithTimeout(ctx, time.Second)
			raw, err := s.loadTurn(readCtx, cyberTurnKey(k, prev))
			cancel()
			if err == nil && raw != "" {
				var plain string
				plain, err = s.cipher.Decrypt(raw)
				if err == nil {
					var prior cyberTranscript
					err = json.Unmarshal([]byte(plain), &prior)
					if err == nil {
						t.Messages = prior.Messages
						t.Partial = prior.Partial
					}
				}
			}
			if err != nil {
				slog.Error("cyber prior turn unavailable", "error", err)
			}
		}
	}
	if root.Get("conversation").Exists() {
		t.Partial = true
	}
	start := len(t.Messages)
	for _, name := range []string{"system", "instructions"} {
		t.Messages = append(t.Messages, cyberMessages(root.Get(name), "system")...)
	}
	input := root.Get("input")
	if !input.Exists() {
		input = root.Get("messages")
	}
	current := cyberMessages(input, "user")
	if !slices.ContainsFunc(current, func(m CyberMessage) bool { return m.Text != "[附件已省略]" }) {
		t.Messages = nil
		return t
	}
	for _, m := range current {
		if m.Role == "user" && m.Text != "[附件已省略]" {
			t.Latest = len(t.Messages)
		}
		t.Messages = append(t.Messages, m)
	}
	for i := start; i < len(t.Messages); i++ {
		t.Messages[i].Text = cyberRedactKey(k, t.Messages[i].Text)
		if t.Messages[i].Text == "[附件已省略]" {
			t.Partial = true
		}
	}
	return t
}

func (s *CyberCenter) evidence(ctx context.Context, cache bool, k *APIKey, body []byte, message string) (string, string, error) {
	if !s.persistentKey {
		return "", "", ErrCyberKey
	}
	t := s.transcript(ctx, cache, k, body)
	if len(t.Messages) == 0 {
		return "", "", errors.New("no supported message content")
	}
	t.Error = cyberRedactKey(k, message)
	state := "context"
	if t.Partial {
		state = "partial"
	} else if len(t.Messages) == 1 {
		state = "current"
	}
	data, err := json.Marshal(t)
	if err != nil {
		return "", "", err
	}
	encrypted, err := s.cipher.Encrypt(string(data))
	return state, encrypted, err
}

// Capture only a completed Responses result, never deltas or hidden reasoning.
func observeCyberOutput(c *gin.Context, payload []byte, event string) {
	if c == nil || (event != "response.completed" && event != "response.done" && event != "" && event != "response") || !c.GetBool(CyberCacheKey) {
		return
	}
	root := openAIRequestPayloadView(payload)
	if id := root.Get("id").String(); id != "" {
		c.Set(cyberOutputKey, cyberOutput{id, cyberMessages(root.Get("output"), "assistant")})
	}
}

type cyberOutput struct {
	id       string
	messages []CyberMessage
}

func (s *CyberCenter) CacheTurn(c *gin.Context, k *APIKey, body []byte, id string) error {
	if !s.persistentKey || id == "" || !c.GetBool(CyberCacheKey) {
		return nil
	}
	ctx := c.Request.Context()
	t := s.transcript(ctx, true, k, body)
	if len(t.Messages) == 0 {
		return nil
	}
	v, _ := c.Get(cyberOutputKey)
	out, _ := v.(cyberOutput)
	if out.id == id && len(out.messages) > 0 {
		for _, msg := range out.messages {
			msg.Text = cyberRedactKey(k, msg.Text)
			t.Messages = append(t.Messages, msg)
		}
	} else {
		t.Partial = true
	}
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("cyber turn exceeds 1 MiB cache limit")
	}
	encrypted, err := s.cipher.Encrypt(string(data))
	if err != nil {
		return err
	}
	return s.saveTurn(ctx, cyberTurnKey(k, strings.TrimSpace(id)), encrypted)
}
