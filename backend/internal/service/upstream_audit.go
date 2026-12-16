package service

import (
	"context"
	"encoding/json"
	"time"
)

// The account stats price is a pre-multiplier basis, not an upstream debit.
type UpstreamAuditSample struct {
	RequestID *string   `json:"request_id"`
	Model     string    `json:"model"`
	Group     string    `json:"group"`
	Base      float64   `json:"base"`
	Rate      float64   `json:"rate"`
	SaleRate  float64   `json:"sale_rate"`
	Charged   float64   `json:"charged"`
	At        time.Time `json:"at"`
}

type UpstreamAuditAccount struct {
	PurchasePrice *float64              `json:"purchase_price"`
	SalePrice     *float64              `json:"sale_price"`
	ID            int64                 `json:"id"`
	Name          string                `json:"name"`
	Platform      string                `json:"platform"`
	Rate          float64               `json:"rate"`
	Declared      *float64              `json:"declared"`
	Groups        []string              `json:"groups"`
	Samples       []UpstreamAuditSample `json:"samples"`
}

// Only wallet token charges have comparable per-request revenue. Limit each
// account independently before checking IDs against its entire retained history.
// A reused upstream ID cannot safely identify even a single visible sample.
const upstreamAuditSQL = `WITH page AS (
 SELECT count(*) OVER () AS total, a.id, a.name, a.platform, a.rate_multiplier,
        a.extra->'upstream_billing_probe' AS probe,
        (SELECT json_agg(g.name ORDER BY g.name) FROM account_groups ag
         JOIN groups g ON g.id=ag.group_id AND g.deleted_at IS NULL WHERE ag.account_id=a.id) AS members
 FROM accounts a
 WHERE a.deleted_at IS NULL AND a.type='apikey'
   AND ($1='' OR strpos(lower(a.name), lower($1))>0 OR EXISTS (
     SELECT 1 FROM account_groups ag JOIN groups g ON g.id=ag.group_id
     WHERE ag.account_id=a.id AND g.deleted_at IS NULL AND strpos(lower(g.name), lower($1))>0))
 ORDER BY a.name,a.id LIMIT $2 OFFSET $3
)
SELECT p.total,p.id,p.name,p.platform,p.rate_multiplier,COALESCE(p.members,'[]'),p.probe,
       NULLIF(buy.value,'')::float8,NULLIF(sell.value,'')::float8,
       COALESCE((SELECT json_agg(json_build_object(
         'request_id', CASE WHEN u.upstream_request_id<>'' AND NOT EXISTS (
           SELECT 1 FROM usage_logs dup WHERE dup.upstream_request_id=u.upstream_request_id
             AND dup.account_id=p.id AND dup.id<>u.id) THEN u.upstream_request_id END,
         'model',COALESCE(NULLIF(u.upstream_model,''),u.model),'group',COALESCE(g.name,''),
         'base',COALESCE(u.account_stats_cost,u.total_cost),'rate',COALESCE(u.account_rate_multiplier,1),
         'sale_rate',u.rate_multiplier,'charged',u.actual_cost,'at',u.created_at) ORDER BY u.created_at DESC,u.id DESC)
        FROM (SELECT id,upstream_request_id,upstream_model,model,served_group_id,group_id,
                     account_stats_cost,total_cost,account_rate_multiplier,rate_multiplier,actual_cost,created_at
              FROM usage_logs WHERE account_id=p.id AND billing_type=0 AND billing_mode='token' AND actual_cost>0
              ORDER BY created_at DESC,id DESC LIMIT 50) u
        LEFT JOIN groups g ON g.id=COALESCE(u.served_group_id,u.group_id)), '[]')
FROM page p
LEFT JOIN settings buy ON buy.key='upstream_audit_buy_' || p.id::text
LEFT JOIN settings sell ON sell.key='upstream_audit_sell'
ORDER BY p.name,p.id`

func (s *UsageService) UpstreamAudit(ctx context.Context, search string, page, size int, now time.Time) ([]UpstreamAuditAccount, int64, error) {
	rows, err := s.entClient.QueryContext(ctx, upstreamAuditSQL, search, size, (page-1)*size)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]UpstreamAuditAccount, 0, size)
	var total int64
	for rows.Next() {
		var a UpstreamAuditAccount
		var groups, probe, samples []byte
		if err := rows.Scan(&total, &a.ID, &a.Name, &a.Platform, &a.Rate, &groups, &probe, &a.PurchasePrice, &a.SalePrice, &samples); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(groups, &a.Groups); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(samples, &a.Samples); err != nil {
			return nil, 0, err
		}
		if len(probe) > 0 {
			var snap UpstreamBillingProbeSnapshot
			if err := json.Unmarshal(probe, &snap); err != nil {
				return nil, 0, err
			}
			// Compare base to base. A peak factor at probe time is not the account's base rate.
			if snap.Status == UpstreamBillingProbeStatusOK && snap.FreshUntil != nil && now.Before(*snap.FreshUntil) {
				if rate, ok := resolveAccountExtraNumber(snap.Data, "resolved_rate_multiplier"); ok {
					a.Declared = &rate
				}
			}
		}
		items = append(items, a)
	}
	return items, total, rows.Err()
}

// Only administrator-entered unit prices are persisted, never statement rows.
func (s *UsageService) SaveUpstreamAuditPrices(ctx context.Context, id int64, prices map[string]*float64) error {
	data, err := json.Marshal(prices)
	if err != nil {
		return err
	}
	result, err := s.entClient.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at)
SELECT CASE price.key WHEN 'purchase_price' THEN 'upstream_audit_buy_' || a.id::text ELSE 'upstream_audit_sell' END,
       COALESCE(price.value,''), NOW()
FROM accounts a CROSS JOIN jsonb_each_text($2::jsonb) price
WHERE a.id=$1 AND a.type='apikey' AND a.deleted_at IS NULL
ON CONFLICT (key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, id, string(data))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrAccountNotFound
	}
	return nil
}
