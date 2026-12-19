package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Test-only reversible encoding lets the tests inspect exactly what enters the encryptor.
type cyberTestCipher struct{}

func (cyberTestCipher) Encrypt(v string) (string, error) {
	return base64.StdEncoding.EncodeToString([]byte(v)), nil
}
func (cyberTestCipher) Decrypt(v string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(v)
	return string(b), err
}
func TestCyberCenterTranscript(t *testing.T) {
	ctx := context.Background()
	k := &APIKey{ID: 2, UserID: 1, Key: "example-private-key"}
	cache := map[string]string{}
	s := CyberCenter{persistentKey: true, cipher: cyberTestCipher{}, saveTurn: func(_ context.Context, k, v string) error { cache[k] = v; return nil }, loadTurn: func(_ context.Context, k string) (string, error) { return cache[k], nil }}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(CyberCacheKey, true)
	observeCyberOutput(c, []byte(`{"type":"response.completed","response":{"id":"resp_1","output":[{"type":"reasoning","text":"private reasoning"},{"role":"assistant","content":[{"type":"output_text","text":"hello"}]}]}}`), "response.completed")
	require.NoError(t, s.CacheTurn(c, k, []byte(`{"input":"first"}`), "resp_1"))
	body := []byte(`{"previous_response_id":"resp_1","input":[{"type":"function_call_output","output":[{"type":"input_file","file_data":"sensitive-bytes"},{"type":"input_text","text":"Bearer short and example-private-key"}]},{"type":"function_call","arguments":"{\"password\":\"secret-string\"}"},{"role":"user","content":[{"type":"input_text","text":"second"},{"type":"input_image","image_url":"imagebytes"}]}],"authorization":"secret-token"}`)
	state, raw, err := s.evidence(ctx, true, k, body, "Cookie: sid=12345; admin=abcdef")
	require.NoError(t, err)
	require.Equal(t, "partial", state)
	plain, err := s.cipher.Decrypt(raw)
	require.NoError(t, err)
	for _, bad := range []string{"secret-string", "secret-token", "imagebytes", "sid=", "admin=", "private reasoning", "sensitive-bytes", "short", k.Key} {
		require.NotContains(t, plain, bad)
	}
	var tr cyberTranscript
	require.NoError(t, json.Unmarshal([]byte(plain), &tr))
	require.Equal(t, "first", tr.Messages[0].Text)
	require.Equal(t, "hello", tr.Messages[1].Text)
	require.Equal(t, "second", tr.Messages[tr.Latest].Text)
	for _, other := range []*APIKey{{ID: 3, UserID: 1}, {ID: 2, UserID: 3}} {
		tr = s.transcript(ctx, true, other, body)
		require.True(t, tr.Partial)
		require.NotContains(t, tr.Messages, CyberMessage{"user", "first"})
	}
	require.True(t, s.transcript(ctx, false, k, body).Partial)
}
func TestCyberCenterPostgres(t *testing.T) {
	dsn := os.Getenv("CYBER_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database (CYBER_TEST_DSN)")
	}
	ctx := context.Background()
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer func() { _ = admin.Close() }()
	schema := "cy_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = admin.Exec(`CREATE SCHEMA ` + schema)
	require.NoError(t, err)
	defer func() { _, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); require.NoError(t, err) }()
	db, err := sql.Open("postgres", dsn+" search_path="+schema)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	exec := func(q string, args ...any) { t.Helper(); _, err := db.Exec(q, args...); require.NoError(t, err) }
	exec(`CREATE TABLE users(id bigint PRIMARY KEY,balance numeric(20,8),email text,deleted_at timestamptz,updated_at timestamptz);INSERT INTO users VALUES(1,100,'one@example.test'),(2,1,'two@example.test');CREATE TABLE redeem_codes(id bigserial PRIMARY KEY,code varchar(32) UNIQUE,type text,value numeric(20,8),status text,used_by bigint,used_at timestamptz,notes text,created_at timestamptz);`)
	migration, err := os.ReadFile("../../migrations/264_cyber_security_events.sql")
	require.NoError(t, err)
	exec(string(migration))
	s := CyberCenter{db: db, persistentKey: true, cipher: cyberTestCipher{}}
	k := &APIKey{ID: 42, UserID: 1}
	record := func(token string, general bool, input string) CyberReceipt {
		t.Helper()
		r, err := s.Record(ctx, token, k, general, CyberMetadata{Model: "example"}, []byte(input), "policy")
		require.NoError(t, err)
		return r
	}
	const body = `{"input":"audit text"}`
	require.Zero(t, record(uuid.NewString(), false, body).ID)
	cfg := CyberSettings{Enabled: true, Allowlist: []int64{1, 2}}
	require.NoError(t, s.Configure(ctx, cfg))
	charge := CyberDecision{Action: "charge", Reason: "internal notes", Amount: "20.001", Confirmed: true}
	white := record(uuid.NewString(), false, body)
	require.Nil(t, white.Until)
	require.Equal(t, "cyber", white.Exemption)
	require.ErrorIs(t, s.Decide(ctx, white.ID, 9, charge), ErrCyberConflict)
	cfg.Allowlist = []int64{}
	require.NoError(t, s.Configure(ctx, cfg))
	require.Equal(t, "general", record(uuid.NewString(), true, body).Exemption)
	token := uuid.NewString()
	r := record(token, false, body)
	require.NotNil(t, r.Until)
	require.Zero(t, record(token, false, body).ID)
	seconds, _, err := s.Admission(ctx, 42)
	require.NoError(t, err)
	require.InDelta(t, 86400, seconds, 2)
	seconds, _, err = s.Admission(ctx, 43)
	require.NoError(t, err)
	require.Zero(t, seconds)
	pauses, err := s.Pauses(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, r.ID, pauses[42].ID)
	list, err := s.List(ctx, CyberFilter{Status: "pending", Search: "one@", Repeat: true}, 1, 20)
	require.NoError(t, err)
	require.Contains(t, string(list), "example")
	require.NotContains(t, string(list), "audit text")
	detail, err := s.Detail(ctx, r.ID, 9)
	require.NoError(t, err)
	require.Contains(t, string(detail.Evidence), "audit text")
	require.Contains(t, string(detail.Event), `"balance": "100.00000000"`)
	require.ErrorIs(t, s.Decide(ctx, r.ID, 9, CyberDecision{Action: "charge", Amount: "10", Reason: "missing confirmation"}), ErrCyberInput)
	for _, amount := range []string{"-1", "0", "0.000", "0.000000001", "101", "1e2"} {
		d := charge
		d.Amount = amount
		require.Error(t, s.Decide(ctx, r.ID, 9, d))
	}
	exec(`ALTER TABLE redeem_codes ADD CONSTRAINT inject_failure CHECK(false)`)
	require.Error(t, s.Decide(ctx, r.ID, 9, charge))
	exec(`ALTER TABLE redeem_codes DROP CONSTRAINT inject_failure`)
	check := func(want string, n int) {
		t.Helper()
		var balance string
		var count int
		require.NoError(t, db.QueryRow(`SELECT balance::text,(SELECT count(*) FROM redeem_codes WHERE notes NOT LIKE '%internal notes%') FROM users WHERE id=1`).Scan(&balance, &count))
		require.Equal(t, want, balance)
		require.Equal(t, n, count)
	}
	check("100.00000000", 0)
	race := func(id int64, choices ...CyberDecision) {
		t.Helper()
		ch := make(chan error, 12)
		for i := 0; i < 12; i++ {
			go func() { ch <- s.Decide(ctx, id, int64(10+i), choices[i%len(choices)]) }()
		}
		won := 0
		for range 12 {
			err := <-ch
			if err == nil {
				won++
			} else {
				require.True(t, errors.Is(err, ErrCyberConflict), "%v", err)
			}
		}
		require.Equal(t, 1, won)
	}
	race(r.ID, charge)
	check("79.99900000", 1)
	second := record(uuid.NewString(), false, body)
	race(r.ID, CyberDecision{Action: "refund", Confirmed: true, Reason: "test"})
	check("100.00000000", 2)
	seconds, _, err = s.Admission(ctx, 42)
	require.NoError(t, err)
	require.Positive(t, seconds)
	require.NoError(t, s.Decide(ctx, second.ID, 10, CyberDecision{Action: "release", Reason: "verified"}))
	seconds, _, err = s.Admission(ctx, 42)
	require.NoError(t, err)
	require.Zero(t, seconds)
	race(second.ID, charge, CyberDecision{Action: "mistake", Reason: "test"})
	for _, empty := range []string{`{}`, `{"input":"  "}`, `{"input":[{"type":"input_image","image_url":"test"}]}`} {
		bad := record(uuid.NewString(), false, empty)
		require.ErrorIs(t, s.Decide(ctx, bad.ID, 9, charge), ErrCyberEvidence)
	}
	old := record(uuid.NewString(), false, body)
	exec(`UPDATE cyber_security_events SET created_at=now()-interval '31 days',suspended_until=now()-interval '30 days'`)
	require.ErrorIs(t, s.Decide(ctx, old.ID, 9, charge), ErrCyberEvidence)
	require.NoError(t, s.Cleanup(ctx))
	detail, err = s.Detail(ctx, old.ID, 9)
	require.NoError(t, err)
	require.Empty(t, detail.Evidence)
	require.Contains(t, string(detail.Event), "cleared")
	exec(`UPDATE cyber_security_events SET created_at=$1`, time.Now().Add(-181*24*time.Hour))
	require.NoError(t, s.Cleanup(ctx))
	_, err = s.Detail(ctx, old.ID, 9)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
