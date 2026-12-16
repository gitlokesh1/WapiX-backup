-- WapiX admin controls (13 Dec 2026): customer rate limit, view-as
-- (sirf dekhne wala session), app settings (queue pause, send
-- interval, announcement, plan prices), audit log aur webhook
-- delivery record.
--
-- Migration surakshit hai: sirf naye column/table judte hain, purana
-- data bilkul nahi chheda jaata. Rate limit column NULL = default
-- (120 request/min, 30 message/min) — keemat/ank pehle se nahi
-- lagaye gaye hain.

ALTER TABLE customers
    ADD COLUMN requests_per_minute INT
        CHECK (requests_per_minute IS NULL OR requests_per_minute > 0),
    ADD COLUMN messages_per_minute INT
        CHECK (messages_per_minute IS NULL OR messages_per_minute > 0);

-- View-as session aam customer session hi hai, bas read_only=true:
-- isse sirf GET chalega, koi badlav nahi. Samay-seema chhoti (1
-- ghanta) API parat lagati hai.
ALTER TABLE auth_sessions
    ADD COLUMN read_only BOOLEAN NOT NULL DEFAULT false;

-- App settings: key-value. queue_paused / send_interval_ms /
-- announcement (JSON) / plan_prices (JSON) yahin rehte hain, taaki
-- restart ke baad bhi admin ki setting yaad rahe.
CREATE TABLE app_settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Audit log: har admin badlav ka record — kaun (actor), kya
-- (action), kis par (target), chhota varnan (detail). Secret
-- (password/key/token) isme kabhi nahi jaata.
CREATE TABLE audit_log (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor      TEXT NOT NULL,
    action     TEXT NOT NULL,
    target     TEXT NOT NULL DEFAULT '',
    detail     TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX audit_log_created_idx ON audit_log (created_at DESC, id DESC);

-- Webhook delivery: har event bhejne ka record — kitni koshish
-- hui (attempts), aakhri galti (last_error), sthiti
-- pending/delivered/failed. instance_name us samay ka naam hai,
-- taaki instance delete ho jaye to bhi record samajh aaye.
-- url me query/userinfo nahi rakha jaata (usme aksar gupt token
-- hota hai).
CREATE TABLE webhook_deliveries (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    instance_id   UUID REFERENCES instances(id) ON DELETE SET NULL,
    instance_name TEXT NOT NULL DEFAULT '',
    event         TEXT NOT NULL,
    url           TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts      INT NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX webhook_deliveries_created_idx
    ON webhook_deliveries (created_at DESC, id DESC);
CREATE INDEX webhook_deliveries_status_idx
    ON webhook_deliveries (status, created_at DESC);

CREATE INDEX messages_created_idx ON messages (created_at DESC, id DESC);
