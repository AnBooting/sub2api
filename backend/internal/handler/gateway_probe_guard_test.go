//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGatewayProbeGuard(t *testing.T) {
	const chat = `{"model":"client-model","messages":[{"role":"user","content":"hi"}],"max_tokens":16}`
	const msg = `{"model":"client-model","messages":[{"role":"user","content":[{"type":"text","text":"  你好！ "}]}],"max_tokens":2}`
	const input = `{"model":"client-model","input":[{"role":"user","content":"hi"}]}`
	check := func(t *testing.T, rec *httptest.ResponseRecorder, calls, charges int) {
		t.Helper()
		require.Equal(t, http.StatusBadRequest, rec.Code, "upstream=%d ledger=%d: %s", calls, charges, rec.Body.String())
		require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "probe")
		require.Contains(t, rec.Body.String(), "probe_blocked")
		require.Zero(t, calls)
		require.Zero(t, charges)
	}
	t.Run("chat", func(t *testing.T) {
		f := newSharedLockedFixture(t, true, "")
		f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
		rec := f.serveChat(t, chat)
		check(t, rec, len(f.upstream.callList()), len(f.ledger.commands))
	})
	t.Run("native chat", func(t *testing.T) {
		f := newOpenAICCLockedFixture(t, true, "")
		f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
		rec := serveOpenAICCLockedBody(t, f, chat)
		check(t, rec, len(f.upstream.callList()), len(f.ledger.commands))
	})
	t.Run("messages", func(t *testing.T) {
		f := newSharedLockedFixture(t, true, "")
		f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
		rec := f.serve(t, "/v1/messages", msg, func(h *GatewayHandler, c *gin.Context) { h.Messages(c) })
		check(t, rec, len(f.upstream.callList()), len(f.ledger.commands))
		require.Equal(t, "error", gjson.GetBytes(rec.Body.Bytes(), "type").String())
	})
	t.Run("dispatch messages", func(t *testing.T) {
		f := newLockedHTTPFixture(t, false)
		f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
		f.key.Group.AllowMessagesDispatch = true
		rec := serveOpenAIMessagesBody(t, f, msg)
		check(t, rec, len(f.upstream.calls), len(f.ledger.commands))
	})
	t.Run("responses", func(t *testing.T) {
		f := newSharedLockedFixture(t, true, "")
		f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
		rec := f.serveResponses(t, input)
		check(t, rec, len(f.upstream.callList()), len(f.ledger.commands))
	})
	t.Run("native responses", func(t *testing.T) {
		f := newLockedHTTPFixture(t, false)
		f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
		rec, _ := f.requestBody(t, input, nil)
		check(t, rec, len(f.upstream.calls), len(f.ledger.commands))
	})
	for _, action := range []string{"generateContent", "streamGenerateContent"} {
		t.Run(action, func(t *testing.T) {
			f := newGeminiLockedFixture(t, true, "")
			f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
			rec := f.serve(t, action)
			check(t, rec, len(f.upstream.callList()), len(f.ledger.commands))
			require.Equal(t, int64(400), gjson.GetBytes(rec.Body.Bytes(), "error.code").Int())
		})
	}
}

func TestGatewayProbeGuardLegitimateTraffic(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		disabled     bool
	}{
		{"question", `"input":"你好，今天可以帮我看一下日志吗？"`, false},
		{"multi turn", `"input":[{"role":"assistant","content":"say hi"},{"role":"user","content":"hi"}]`, false},
		{"instructions", `"input":"hi","instructions":"Translate the following into French"`, false},
		{"disabled", `"input":"hi"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLockedHTTPFixture(t, false)
			f.handler.cfg.Gateway.ProbeGuard = config.DefaultProbeGuardConfig()
			f.handler.cfg.Gateway.ProbeGuard.Enabled = !tc.disabled
			rec, _ := f.requestBody(t, `{"model":"client-model","stream":false,`+tc.fields+`}`, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Len(t, f.upstream.calls, 1)
			require.Len(t, f.ledger.commands, 1)
		})
	}
}
