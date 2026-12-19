package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// CyberCenter is shared by key admission, upstream reporting and the admin API.
// Only the database owns suspensions; key status and authentication caches are not timers.
type CyberCenter struct {
	db            *sql.DB
	cipher        SecretEncryptor
	persistentKey bool
	loadTurn      func(context.Context, string) (string, error)
	saveTurn      func(context.Context, string, string) error
	email         *EmailService
	billing       *BillingCacheService
	keys          *APIKeyService
}

type CyberSettings struct {
	Enabled       bool    `json:"enabled"`
	CacheTurns    bool    `json:"cache_turns"`
	Allowlist     []int64 `json:"allowlist"`
	PersistentKey bool    `json:"persistent_key"`
}

func (s *CyberCenter) Settings(ctx context.Context) (CyberSettings, error) {
	out := CyberSettings{PersistentKey: s.persistentKey}
	var ids []byte
	if err := s.db.QueryRowContext(ctx, `SELECT enabled,cache_turns,allowlist FROM cyber_policy_settings`).Scan(&out.Enabled, &out.CacheTurns, &ids); err != nil {
		return out, err
	}
	err := json.Unmarshal(ids, &out.Allowlist)
	return out, err
}

var ErrCyberInput = errors.New("请检查用户、金额、原因及确认选项")
var ErrCyberKey = errors.New("启用前须配置持久化的 TOTP 加密密钥")
var ErrCyberConflict = errors.New("事件已处理、暂停已结束或操作不适用于当前状态，请查看最新记录")
var ErrCyberFunds = errors.New("用户不存在或可用余额不足")
var ErrCyberEvidence = errors.New("证据不可用，无法扣款")

func (s *CyberCenter) Configure(ctx context.Context, v CyberSettings) error {
	if v.Enabled && !s.persistentKey {
		return ErrCyberKey
	}
	if v.Allowlist == nil {
		return ErrCyberInput
	}
	ids, err := json.Marshal(v.Allowlist)
	if err != nil {
		return err
	}
	r, err := s.db.ExecContext(ctx, `UPDATE cyber_policy_settings SET enabled=$1,cache_turns=$2,allowlist=$3::jsonb
 WHERE (SELECT count(*) FROM users WHERE deleted_at IS NULL AND id IN (SELECT value::bigint FROM jsonb_array_elements_text($3::jsonb)))=jsonb_array_length($3::jsonb)`, v.Enabled, v.CacheTurns, string(ids))
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrCyberInput
	}
	return nil
}

type CyberPause struct {
	ID        int64     `json:"id"`
	Until     time.Time `json:"until"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *CyberCenter) Pauses(ctx context.Context, uid int64) (map[int64]CyberPause, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT ON(key_id) key_id,id,suspended_until,created_at FROM cyber_security_events WHERE user_id=$1 AND released_at IS NULL AND suspended_until>now() ORDER BY key_id,suspended_until DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]CyberPause{}
	for rows.Next() {
		var k int64
		var p CyberPause
		if err := rows.Scan(&k, &p.ID, &p.Until, &p.CreatedAt); err != nil {
			return nil, err
		}
		out[k] = p
	}
	return out, rows.Err()
}

func (s *CyberCenter) Admission(ctx context.Context, keyID int64) (seconds int, cache bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT ceil(extract(epoch FROM suspended_until-now()))::int FROM cyber_security_events WHERE key_id=$1 AND released_at IS NULL AND suspended_until>now() ORDER BY suspended_until DESC LIMIT 1),0), enabled AND cache_turns FROM cyber_policy_settings`, keyID).Scan(&seconds, &cache)
	return
}

type CyberMetadata struct {
	Request    string `json:"request"`
	Upstream   string `json:"upstream"`
	Session    string `json:"session"`
	Model      string `json:"model"`
	Endpoint   string `json:"endpoint"`
	Channel    int64  `json:"channel"`
	Group      *int64 `json:"group"`
	Account    int64  `json:"account"`
	KeyName    string `json:"key_name"`
	KeyMask    string `json:"key_mask"`
	HTTPStatus int    `json:"http_status"`
}
type CyberReceipt struct {
	ID        int64
	Exemption string
	Until     *time.Time
}

// The turn token is generated on the server, never derived from a client-supplied request ID.
func (s *CyberCenter) Record(ctx context.Context, turn string, key *APIKey, general bool, meta CyberMetadata, body []byte, message string) (CyberReceipt, error) {
	var out CyberReceipt
	cfg, err := s.Settings(ctx)
	if err != nil || !cfg.Enabled {
		return out, err
	}
	if general {
		out.Exemption = "general"
	}
	for _, id := range cfg.Allowlist {
		if id == key.UserID {
			if general {
				out.Exemption = "both"
			} else {
				out.Exemption = "cyber"
			}
			break
		}
	}
	meta.KeyName = cyberRedactKey(key, key.Name)
	meta.Model = cyberRedactKey(key, meta.Model)
	meta.Endpoint = cyberRedactKey(key, meta.Endpoint)
	meta.Request = cyberReference(key, meta.Request)
	meta.Upstream = cyberReference(key, meta.Upstream)
	if meta.Session != "" {
		meta.Session = fmt.Sprintf("%x", sha256.Sum256([]byte(meta.Session)))[:16]
	}
	if len(key.Key) > 8 {
		meta.KeyMask = "***" + key.Key[len(key.Key)-4:]
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return out, err
	}
	state, encrypted, err := s.evidence(ctx, cfg.CacheTurns, key, body, message)
	if err != nil {
		slog.Error("cyber evidence collection failed", "turn", turn, "error", err)
		state = "failed"
		encrypted = ""
	}
	err = s.db.QueryRowContext(ctx, `INSERT INTO cyber_security_events(turn_id,user_id,key_id,metadata,exemption,status,suspended_until,evidence_state,evidence)
 VALUES($1,$2,$3,$4,$5,CASE WHEN $5='' THEN 'pending' ELSE 'record' END,CASE WHEN $5='' THEN now()+interval '24 hours' END,$6,nullif($7,''))
 ON CONFLICT(turn_id) DO NOTHING RETURNING id,suspended_until`, turn, key.UserID, key.ID, string(data), out.Exemption, state, encrypted).Scan(&out.ID, &out.Until)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	return out, err
}

func (s *CyberCenter) Cleanup(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE cyber_security_events SET evidence=NULL,evidence_state='cleared' WHERE created_at<=now()-interval '720 hours' AND evidence IS NOT NULL`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM cyber_security_events WHERE created_at<=now()-interval '4320 hours'`)
	return err
}

type CyberDecision struct {
	Action    string `json:"action"`
	Reason    string `json:"reason"`
	Amount    string `json:"amount"`
	Confirmed bool   `json:"confirmed"`
}

var cyberAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?$`)

// Lock exactly one event. Wallet changes, the user's existing balance ledger and
// the internal action must either all commit or leave the event reviewable.
func (s *CyberCenter) Decide(ctx context.Context, id, actor int64, d CyberDecision) error {
	d.Reason = strings.TrimSpace(d.Reason)
	if d.Reason == "" || len(d.Reason) > 2000 || actor <= 0 {
		return ErrCyberInput
	}
	money := d.Action == "charge" || d.Action == "refund"
	if money && !d.Confirmed {
		return ErrCyberInput
	}
	if d.Action == "charge" && (!cyberAmount.MatchString(d.Amount) || strings.Trim(d.Amount, "0.") == "") {
		return ErrCyberInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var uid int64
	var status, amount, proof string
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT user_id,status,coalesce(amount::text,''),coalesce(suspended_until>now() AND released_at IS NULL,false),CASE WHEN created_at>now()-interval '720 hours' AND $2='charge' THEN coalesce(evidence,'') ELSE '' END FROM cyber_security_events WHERE id=$1 FOR UPDATE`, id, d.Action).Scan(&uid, &status, &amount, &active, &proof)
	if err != nil {
		return err
	}
	next := status
	release := false
	switch d.Action {
	case "release":
		if !active {
			return ErrCyberConflict
		}
		release = true
	case "refund":
		if status != "charged" {
			return ErrCyberConflict
		}
		next = "refunded"
		release = active
	case "charge", "close", "mistake":
		if status != "pending" {
			return ErrCyberConflict
		}
		switch d.Action {
		case "charge":
			if proof == "" {
				return ErrCyberEvidence
			}
			if _, err = s.cipher.Decrypt(proof); err != nil {
				return fmt.Errorf("%w: %w", ErrCyberEvidence, err)
			}
			next = "charged"
			amount = d.Amount
		case "close":
			next = "closed"
		case "mistake":
			next = "mistake"
			release = active
		}
	default:
		return ErrCyberInput
	}
	var change, after *string
	var ledger *int64
	var email, description string
	if money {
		delta := amount
		label := "安全事件退款"
		if d.Action == "charge" {
			delta = "-" + amount
			label = "安全事件人工扣款"
		}
		change = &delta
		err = tx.QueryRowContext(ctx, `UPDATE users SET balance=balance+$2::numeric,updated_at=now() WHERE id=$1 AND deleted_at IS NULL AND ($2::numeric>0 OR balance>=-$2::numeric) RETURNING balance::text,email`, uid, delta).Scan(&after, &email)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCyberFunds
		}
		if err != nil {
			return err
		}
		code, err := GenerateRedeemCode()
		if err != nil {
			return err
		}
		description = fmt.Sprintf("%s · CY-%d", label, id)
		err = tx.QueryRowContext(ctx, `INSERT INTO redeem_codes(code,type,value,status,used_by,used_at,notes,created_at) VALUES($1,'admin_balance',$2,'used',$3,now(),$4,now()) RETURNING id`, code, delta, uid, description).Scan(&ledger)
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE cyber_security_events SET status=$2,amount=nullif($3,'')::numeric,
 handled_by=CASE WHEN status<>$2 THEN $4 ELSE handled_by END,handled_at=CASE WHEN status<>$2 THEN now() ELSE handled_at END,
 released_at=CASE WHEN $5 THEN now() ELSE released_at END WHERE id=$1`, id, next, amount, actor, release)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cyber_event_actions(event_id,actor_id,action,reason,ledger_id,change,balance_after) VALUES($1,$2,$3,$4,$5,$6,$7)`, id, actor, d.Action, cyberRedact(d.Reason), ledger, change, after)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if money {
		post, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if s.billing != nil {
			if err = s.billing.InvalidateUserBalance(post, uid); err != nil {
				slog.Error("cyber balance invalidation", "event", id, "error", err)
			}
		}
		if s.keys != nil {
			s.keys.InvalidateAuthCacheByUserID(post, uid)
		}
		s.Notify(email, description+" · "+amount+" Credit")
	}
	return nil
}
func (s *CyberCenter) Notify(email, text string) {
	if s.email == nil || email == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.email.SendEmail(ctx, email, "Cyber 安全事件通知", text+"。如需复核，请联系管理员并提供事件编号。"); err != nil {
			slog.Error("cyber notification failed", "error", err)
		}
	}()
}
