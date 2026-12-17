-- Enable explicitly after configuring a persistent encryption key and retention notice.
CREATE TABLE cyber_policy_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    enabled boolean NOT NULL DEFAULT false,
    cache_turns boolean NOT NULL DEFAULT false,
    allowlist jsonb NOT NULL DEFAULT '[]'::jsonb
);
INSERT INTO cyber_policy_settings DEFAULT VALUES;

CREATE TABLE cyber_security_events (
    id bigserial PRIMARY KEY,
    turn_id uuid UNIQUE NOT NULL,
    user_id bigint NOT NULL,
    key_id bigint NOT NULL,
    metadata jsonb NOT NULL,
    exemption text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    suspended_until timestamptz,
    released_at timestamptz,
    status text NOT NULL CHECK (status IN ('pending','record','closed','mistake','charged','refunded')),
    evidence_state text NOT NULL,
    evidence text,
    handled_by bigint,
    handled_at timestamptz,
    amount numeric(20,8) CHECK (amount > 0)
);
CREATE INDEX cyber_active_keys ON cyber_security_events(key_id, suspended_until DESC) WHERE released_at IS NULL AND suspended_until IS NOT NULL;
CREATE INDEX cyber_user_history ON cyber_security_events(user_id, created_at DESC);
CREATE INDEX cyber_retention ON cyber_security_events(created_at);
CREATE TABLE cyber_event_actions (
    id bigserial PRIMARY KEY,
    event_id bigint NOT NULL REFERENCES cyber_security_events(id) ON DELETE CASCADE,
    actor_id bigint NOT NULL,
    action text NOT NULL,
    reason text NOT NULL DEFAULT '',
    ledger_id bigint,
    change numeric(20,8),
    balance_after numeric(20,8),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX cyber_actions_by_event ON cyber_event_actions(event_id,id);
