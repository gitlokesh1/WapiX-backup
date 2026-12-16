-- WapiX Charan 1 — neev wali schema (docs/architecture.md 3.2, 3.3, 3.5, 4.3).
-- Ek hi PostgreSQL me sab: customer, instance (pakka slot), API key (sirf
-- hash), message queue, webhook, disconnect log.
-- Session store (whatsmeow sqlstore) isi DB me apni table khud banata hai;
-- yahan uski table nahi hai.

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- Customer: plan aur instance seema yahin bandhi hai (Section 6.1).
CREATE TABLE customers (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name           TEXT NOT NULL,
    plan           TEXT NOT NULL DEFAULT 'starter',
    instance_limit INT  NOT NULL DEFAULT 1 CHECK (instance_limit >= 0),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Instance = pakka slot (Section 3.2). Pehchan slot ID hai, number nahi;
-- re-link usi slot me hoga, API key/webhook/itihaas waisa hi rahega.
-- ad_jid poora AD JID (number + device) hai — sirf number se milan kabhi nahi.
-- state par CHECK jaan-boojhkar nahi hai: sthiti ke naam session/engine parat
-- tay karegi (created, link_pending, connected, disconnected, restricted,
-- logged_out, closed...), DB use bandhegi nahi.
CREATE TABLE instances (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id      UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    phone            TEXT,
    ad_jid           TEXT,
    state            TEXT NOT NULL DEFAULT 'created',
    detail           TEXT,
    restricted_until TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX instances_customer_idx ON instances (customer_id);

-- Ek companion session do slot ko kabhi nahi milega (Section 3.2):
-- ek AD JID ek samay me ek hi instance par bandha reh sakta hai.
CREATE UNIQUE INDEX instances_ad_jid_unique_idx
    ON instances (ad_jid)
    WHERE ad_jid IS NOT NULL AND ad_jid <> '';

-- API key (Section 4.3): asal key kabhi DB me nahi, sirf sha256 hash.
-- prefix pehchan ke liye hai (panel me dikhane ko), usse key nahi banti.
-- instance_id NULL = customer ki saajha key; bhara ho to usi instance ki key.
CREATE TABLE api_keys (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    instance_id UUID REFERENCES instances(id) ON DELETE CASCADE,
    name        TEXT NOT NULL DEFAULT '',
    key_hash    TEXT NOT NULL UNIQUE,
    prefix      TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at  TIMESTAMPTZ
);

CREATE INDEX api_keys_customer_idx ON api_keys (customer_id);

-- Message queue (Section 3.5): har message pehle yahin aayega, engine ko
-- seedha kabhi nahi. Restart par kataar yahin se aage badhegi.
-- seq kataar ka pakka kram hai (created_at par barabari ho sakti hai).
CREATE TABLE messages (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    seq           BIGINT GENERATED ALWAYS AS IDENTITY,
    instance_id   UUID NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    to_phone      TEXT NOT NULL,
    text          TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued', 'sending', 'sent', 'failed')),
    wa_message_id TEXT,
    fail_reason   TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at       TIMESTAMPTZ
);

CREATE UNIQUE INDEX messages_seq_unique_idx ON messages (seq);
CREATE INDEX messages_queue_idx ON messages (instance_id, status, seq);

-- Webhook: har instance ka ek URL (Section 4.2). Secret ho to har event par
-- HMAC-SHA256 signature jayega.
CREATE TABLE webhooks (
    instance_id UUID PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    url         TEXT NOT NULL,
    secret      TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Disconnect log (Section 3.7): karan record me rahe, sirf log me nahi.
CREATE TABLE disconnect_logs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    instance_id UUID NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    reason_code INT  NOT NULL DEFAULT 0,
    detail      TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX disconnect_logs_instance_idx
    ON disconnect_logs (instance_id, created_at DESC);
