//go:build unit

package handler

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type cyberKeyRepo struct{ service.APIKeyRepository }

func (cyberKeyRepo) GetByKeyForAuth(_ context.Context, key string) (*service.APIKey, error) {
	id := int64(1851)
	if key == "other" {
		id++
	}
	return &service.APIKey{ID: id, Key: key, UserID: 1751, Status: service.StatusActive, User: &service.User{ID: 1751, Status: service.StatusActive}}, nil
}
func (cyberKeyRepo) UpdateLastUsed(context.Context, int64, time.Time) error { return nil }

func TestCyberCenterGateway(t *testing.T) {
	dsn := os.Getenv("CYBER_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database (CYBER_TEST_DSN)")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer admin.Close()
	schema := "cy_gateway_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = admin.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	defer func() { _, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE"); require.NoError(t, err) }()
	db, err := sql.Open("postgres", dsn+" search_path="+schema)
	require.NoError(t, err)
	defer db.Close()
	migration, err := os.ReadFile("../../migrations/261_cyber_security_events.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(migration) + `CREATE TABLE users(id bigint PRIMARY KEY,deleted_at timestamptz); UPDATE cyber_policy_settings SET enabled=true;`)
	require.NoError(t, err)
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Totp.EncryptionKeyConfigured = true
	cfg.Totp.EncryptionKey = strings.Repeat("ab", 32)
	cipher, err := repository.NewAESEncryptor(cfg)
	require.NoError(t, err)
	wheel, err := service.NewTimingWheelService()
	require.NoError(t, err)
	defer wheel.Stop()
	keys := service.ProvideAPIKeyService(cyberKeyRepo{}, nil, nil, nil, nil, nil, cfg, nil, nil, db, cipher, nil, nil, wheel)
	upstreamDone := make(chan bool, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if _, _, err = conn.Read(ctx); err != nil {
			t.Error(err)
			return
		}
		if err = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.failed","response":{"id":"resp_cyber","model":"gpt-5.1","error":{"code":"cyber_policy","message":"blocked"}}}`)); err != nil {
			t.Error(err)
			return
		}
		_, _, err = conn.Read(ctx)
		upstreamDone <- err == nil
	}))
	defer upstream.Close()
	h := newCyberGatewayHarness(t, upstream.URL, keys, map[string]string{service.SettingKeyCyberSessionBlockEnabled: "false"})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	require.NoError(t, h.clientConn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","input":"sample audit text"}`)))
	_, event, err := h.clientConn.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(event), "cyber_policy")
	require.Eventually(t, func() bool {
		seconds, _, err := keys.Cyber.Admission(ctx, h.apiKey.ID)
		return err == nil && seconds > 0
	}, 2*time.Second, 10*time.Millisecond)
	require.NoError(t, h.clientConn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","input":"next"}`)))
	_, _, err = h.clientConn.Read(ctx)
	require.Equal(t, coderws.StatusPolicyViolation, coderws.CloseStatus(err))
	require.ErrorContains(t, err, "cyber_policy_cooldown")
	select {
	case sent := <-upstreamDone:
		require.False(t, sent)
	case <-ctx.Done():
		t.Fatal("upstream still open")
	}
	select {
	case <-h.handlerDone:
	case <-ctx.Done():
		t.Fatal("handler still running")
	}
	var proof string
	require.NoError(t, db.QueryRow(`SELECT (SELECT evidence FROM cyber_security_events)`).Scan(&proof))
	require.NotContains(t, proof, "sample audit text")
	plain, err := cipher.Decrypt(proof)
	require.NoError(t, err)
	require.Contains(t, plain, "sample audit text")
	router := gin.New()
	router.Use(gin.HandlerFunc(middleware.NewAPIKeyAuthMiddleware(keys, nil, cfg)))
	router.Any("/*path", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct {
		method, path, key string
		code              int
	}{{"POST", "/v1/responses", h.apiKey.Key, 429}, {"POST", "/v1/messages", h.apiKey.Key, 429}, {"POST", "/v1/responses", "other", 204}, {"GET", "/v1/usage", h.apiKey.Key, 204}} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+tc.key)
		router.ServeHTTP(w, req)
		require.Equal(t, tc.code, w.Code, w.Body.String())
		if tc.code == 429 {
			require.NotEmpty(t, w.Header().Get("Retry-After"))
			require.Contains(t, w.Body.String(), "cyber_policy_cooldown")
		}
	}
}
