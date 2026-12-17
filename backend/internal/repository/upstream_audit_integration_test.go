//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Exercise the production query against the migrated schema, in a rolled-back transaction.
func TestUpstreamAuditLocalSamples(t *testing.T) {
	ctx := context.Background()
	client := testEntTx(t).Client()
	user := mustCreateUser(t, client, &service.User{})
	prefix := fmt.Sprintf("audit-%d-", user.ID)
	group := mustCreateGroup(t, client, &service.Group{Name: "team-" + prefix, RateMultiplier: 1})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, GroupID: &group.ID})
	var first int64
	for i := 0; i < 13; i++ {
		a := mustCreateAccount(t, client, &service.Account{Name: fmt.Sprintf("%s%02d", prefix, i), Type: service.AccountTypeAPIKey})
		if i == 0 {
			first = a.ID
			mustBindAccountToGroup(t, client, first, group.ID, 1)
		}
	}
	mustCreateAccount(t, client, &service.Account{Name: prefix + "oauth", Type: service.AccountTypeOAuth})
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := client.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	// 51 eligible rows plus newer media, unbilled, non-wallet and zero-cost rows.
	// The duplicate at position 1 falls outside the 50-row sample but still disqualifies 51.
	exec(`INSERT INTO usage_logs(user_id,api_key_id,account_id,request_id,upstream_request_id,model,upstream_model,served_group_id,
   total_cost,account_stats_cost,actual_cost,account_rate_multiplier,billing_mode,billing_type,
   image_output_tokens,video_count,inbound_endpoint,pricing_snapshot,request_type,created_at)
 SELECT $1,$2,$3,'local-'||i, CASE WHEN i IN (1,51) THEN 'dupe' WHEN i=50 THEN NULL ELSE 'up-'||i END,
   'local','remote-'||i,$4,2, CASE WHEN i=48 THEN 1000000.0000000001 END,CASE WHEN i=53 THEN 0 ELSE 0.0000000001 END,
   CASE WHEN i=49 THEN NULL WHEN i=48 THEN 0 ELSE 0.8 END,CASE WHEN i=54 THEN 'image' ELSE 'token' END,
   CASE WHEN i=55 THEN 1 ELSE 0 END,CASE WHEN i=56 THEN 1 ELSE 0 END,CASE WHEN i=57 THEN 1 ELSE 0 END,
   CASE WHEN i=58 THEN '/v1/audio/speech' END,CASE WHEN i=59 THEN '{"media":{}}'::jsonb END,CASE WHEN i=60 THEN 5 ELSE 1 END,
   now()- (61-i)*interval '1 second' FROM generate_series(1,60) AS i`, user.ID, key.ID, first, group.ID)
	exec(`INSERT INTO usage_billing_dedup(request_id,api_key_id,request_fingerprint)
   SELECT request_id,api_key_id,'test' FROM usage_logs WHERE api_key_id=$1 AND request_id NOT IN ('local-49','local-52')`, key.ID)
	exec(`INSERT INTO usage_billing_dedup_archive(request_id,api_key_id,request_fingerprint,created_at)
   VALUES ('local-49',$1,'test',now())`, key.ID)
	audit := service.NewUsageService(nil, nil, client, nil)
	now := time.Now()
	for page, want := range []int{12, 1, 0} {
		rows, total, err := audit.UpstreamAudit(ctx, prefix, page+1, now)
		require.NoError(t, err)
		require.EqualValues(t, 13, total)
		require.Len(t, rows, want)
		if page == 1 {
			require.Equal(t, prefix+"12", rows[0].Name)
		}
	}
	rows, total, err := audit.UpstreamAudit(ctx, group.Name, 1, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, rows, 1)
	require.Equal(t, first, rows[0].ID)
	require.Equal(t, []string{group.Name}, rows[0].Groups)
	samples := rows[0].Samples
	require.Len(t, samples, 50)
	for i, sample := range samples {
		require.Equal(t, fmt.Sprintf("remote-%d", 51-i), sample.Model)
		require.Equal(t, group.Name, sample.Group)
	}
	require.Equal(t, "duplicate", samples[0].IDStatus)
	require.Equal(t, "missing", samples[1].IDStatus)
	require.Nil(t, samples[1].RequestID)
	require.Equal(t, "unique", samples[2].IDStatus)
	require.Nil(t, samples[2].Rate)
	require.NotNil(t, samples[3].Rate)
	require.Equal(t, "0.0000", *samples[3].Rate)
	require.Equal(t, "1000000.0000000001", samples[3].Base)
	require.Equal(t, "0.0000000001", samples[3].Charged)
	require.Equal(t, "2.0000000000", samples[4].Base)
	t.Log("13 accounts: pages 12/1/0; 50 samples from 60 records; hot/archive, duplicates, missing, NULL vs zero and exact decimals checked")
}
