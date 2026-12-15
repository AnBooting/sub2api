package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// Explicit projection keeps ciphertext and the internal turn token out of list responses.
const cyberSummary = `SELECT e.id,e.user_id,u.email,e.key_id,e.metadata,e.exemption,e.created_at,e.suspended_until,e.released_at,e.status,e.handled_by,e.handled_at,e.amount::text AS amount,
 CASE WHEN e.evidence_state<>'failed' AND e.created_at<=now()-interval '720 hours' THEN 'cleared' ELSE e.evidence_state END evidence_state,
 CASE WHEN e.suspended_until IS NULL THEN 'none' WHEN e.released_at IS NOT NULL THEN 'released' WHEN e.suspended_until<=now() THEN 'expired' ELSE 'active' END restriction
 FROM cyber_security_events e LEFT JOIN users u ON u.id=e.user_id`

type CyberFilter struct {
	Search      string     `form:"q"`
	Status      string     `form:"status"`
	Restriction string     `form:"restriction"`
	Model       string     `form:"model"`
	Group       string     `form:"group"`
	Channel     string     `form:"channel"`
	From        *time.Time `form:"from"`
	Until       *time.Time `form:"until"`
	Repeat      bool       `form:"repeat"`
}

func (s *CyberCenter) List(ctx context.Context, f CyberFilter, page, size int) (json.RawMessage, error) {
	var data json.RawMessage
	err := s.db.QueryRowContext(ctx, `WITH filtered AS (SELECT * FROM (`+cyberSummary+`) x WHERE
 ($1='' OR concat_ws(' ',email,user_id,key_id,'CY-'||id,metadata->>'key_name',metadata->>'key_mask',metadata->>'request',metadata->>'upstream') ILIKE '%'||$1||'%')
 AND ($2='' OR status=$2) AND ($3='' OR restriction=$3) AND ($4='' OR metadata->>'model' ILIKE '%'||$4||'%')
 AND ($5='' OR metadata->>'group'=$5) AND ($6='' OR metadata->>'channel'=$6)
 AND ($7::timestamptz IS NULL OR created_at>=$7) AND ($8::timestamptz IS NULL OR created_at<$8)
 AND (NOT $9 OR user_id IN (SELECT user_id FROM cyber_security_events GROUP BY user_id HAVING count(*)>1))),
 today AS (SELECT date_trunc('day',now(),'Asia/Shanghai') AS start),
 summary AS (SELECT count(*) FILTER(WHERE created_at>=today.start) hits,count(DISTINCT user_id) FILTER(WHERE created_at>=today.start) people,
 count(*) FILTER(WHERE status='pending') pending,count(DISTINCT key_id) FILTER(WHERE released_at IS NULL AND suspended_until>now()) paused,
 (SELECT coalesce(-sum(change),0) FROM cyber_event_actions,today WHERE action='charge' AND created_at>=today.start) charged FROM cyber_security_events,today)
 SELECT json_build_object('stats',(SELECT row_to_json(summary) FROM summary),'total',(SELECT count(*) FROM filtered),'items',COALESCE((SELECT json_agg(t) FROM (SELECT * FROM filtered ORDER BY id DESC LIMIT $10 OFFSET $11) t),'[]'))`, f.Search, f.Status, f.Restriction, f.Model, f.Group, f.Channel, f.From, f.Until, f.Repeat, size, (page-1)*size).Scan(&data)
	return data, err
}

type CyberDetail struct {
	Event    json.RawMessage `json:"event"`
	Actions  json.RawMessage `json:"actions"`
	History  json.RawMessage `json:"history"`
	Evidence json.RawMessage `json:"evidence,omitempty"`
}

func (s *CyberCenter) Detail(ctx context.Context, id, actor int64) (CyberDetail, error) {
	var d CyberDetail
	var proof string
	err := s.db.QueryRowContext(ctx, `SELECT to_jsonb(x)||jsonb_build_object('balance',u.balance::text),
 (SELECT coalesce(json_agg(to_jsonb(a)||jsonb_build_object('change',a.change::text,'balance_after',a.balance_after::text) ORDER BY id DESC),'[]') FROM cyber_event_actions a WHERE event_id=x.id),
 (SELECT json_build_object('day',count(*) FILTER(WHERE created_at>now()-interval '24 hours'),'week',count(*) FILTER(WHERE created_at>now()-interval '168 hours'),'month',count(*),
 'recent',(SELECT coalesce(json_agg(t),'[]') FROM (SELECT id,created_at,status,amount::text AS amount FROM cyber_security_events WHERE user_id=x.user_id AND id<>x.id ORDER BY id DESC LIMIT 10)t)) FROM cyber_security_events WHERE user_id=x.user_id AND created_at>now()-interval '720 hours'),
 CASE WHEN x.evidence_state='cleared' THEN '' ELSE coalesce(e.evidence,'') END
 FROM (`+cyberSummary+`) x JOIN cyber_security_events e ON e.id=x.id LEFT JOIN users u ON u.id=x.user_id WHERE x.id=$1`, id).Scan(&d.Event, &d.Actions, &d.History, &proof)
	if err != nil || proof == "" {
		return d, err
	}
	if _, err = s.db.ExecContext(ctx, `INSERT INTO cyber_event_actions(event_id,actor_id,action) VALUES($1,$2,'view')`, id, actor); err != nil {
		return d, err
	}
	plain, err := s.cipher.Decrypt(proof)
	if err != nil {
		slog.Error("cyber evidence decryption failed", "event", id, "error", err)
		return d, nil
	}
	d.Evidence = json.RawMessage(plain)
	return d, nil
}
