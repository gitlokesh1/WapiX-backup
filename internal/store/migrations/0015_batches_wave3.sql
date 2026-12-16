-- WapiX Special Features Wave 3: batch vistaar.
--
-- batches: 'awaiting_approval' status (require_approval wala batch
-- approve se pehle nahi chalega) aur parent_batch_id (repeat/copy
-- se bana batch apne mool ko dikhata hai; mool hate to SET NULL).
-- Wave 3 settings (kind/poll/voice/location/contact/sticker/status,
-- group_mentions, language_messages, name_image, link_preview,
-- segment_label, repeat, followup, ab_test, preset_name,
-- recipient_limit, require_approval) Wave 2 ki tarah
-- extra_settings JSONB me hi rehte hain.
--
-- batch_recipients: variant (A/B test ka hissa, khali = A/B nahi)
-- aur replied_at (recipient ne jawab diya — followup rukega).
--
-- messages: naye kind (poll/voice/location/contact/sticker) aur
-- payload JSONB (poll sawal/option, location, contact, mention/
-- link-preview flag, naam-wali photo ka data) — kataar restart ke
-- baad bhi poora message bhej sakegi.
--
-- batch_presets: customer ke save kiye settings preset, naam se
-- ek hi (dobara save = taaza ho jayega).
-- batch_audit: batch par hue kaam ka record (created/approved/
-- paused/resumed/cancelled/copied/patched/repeat_scheduled...).
-- batch_links + batch_link_clicks: {{link}} ka redirect token aur
-- har click ka samay — click ginati yahin se sachhi hai.
-- batch_poll_votes: poll vote (ek voter ka taaza vote hi rehta
-- hai, dobara vote = badla hua vote).
-- batch_followups: jawab na aaye to bhejne wale followup message
-- ka pakka record (pending/queued/sent/failed/skipped/cancelled);
-- jawab aate hi pending cancelled ho jaate hain.

ALTER TABLE batches DROP CONSTRAINT batches_status_check;
ALTER TABLE batches ADD CONSTRAINT batches_status_check
    CHECK (status IN ('running', 'paused', 'completed', 'cancelled',
                      'scheduled', 'stopped', 'awaiting_approval'));

ALTER TABLE batches
    ADD COLUMN parent_batch_id UUID REFERENCES batches(id) ON DELETE SET NULL;

ALTER TABLE batch_recipients
    ADD COLUMN variant    TEXT NOT NULL DEFAULT '',
    ADD COLUMN replied_at TIMESTAMPTZ;

ALTER TABLE messages DROP CONSTRAINT messages_kind_check;
ALTER TABLE messages ADD CONSTRAINT messages_kind_check
    CHECK (kind IN ('text', 'media', 'group', 'status',
                    'poll', 'voice', 'location', 'contact', 'sticker'));
ALTER TABLE messages
    ADD COLUMN payload JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE TABLE batch_presets (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    settings    JSONB NOT NULL DEFAULT '{}'::jsonb,
    messages    JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (customer_id, name)
);

CREATE TABLE batch_audit (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id    UUID NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
    customer_id UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    action      TEXT NOT NULL,
    detail      JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX batch_audit_batch_idx ON batch_audit (batch_id, created_at ASC);

CREATE TABLE batch_links (
    token          TEXT PRIMARY KEY,
    batch_id       UUID NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
    recipient_id   UUID REFERENCES batch_recipients(id) ON DELETE SET NULL,
    target_url     TEXT NOT NULL,
    clicks         INT NOT NULL DEFAULT 0 CHECK (clicks >= 0),
    first_click_at TIMESTAMPTZ,
    last_click_at  TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX batch_links_batch_idx ON batch_links (batch_id);

CREATE TABLE batch_link_clicks (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    token      TEXT NOT NULL REFERENCES batch_links(token) ON DELETE CASCADE,
    clicked_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX batch_link_clicks_token_idx ON batch_link_clicks (token, clicked_at);

CREATE TABLE batch_poll_votes (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id            UUID NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
    recipient_id        UUID REFERENCES batch_recipients(id) ON DELETE SET NULL,
    voter_phone         TEXT NOT NULL,
    poll_wa_message_id  TEXT NOT NULL DEFAULT '',
    options             JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (batch_id, voter_phone)
);
CREATE INDEX batch_poll_votes_batch_idx ON batch_poll_votes (batch_id);

CREATE TABLE batch_followups (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id         UUID NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
    recipient_id     UUID NOT NULL REFERENCES batch_recipients(id) ON DELETE CASCADE,
    customer_id      UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    instance_id      UUID NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    phone            TEXT NOT NULL,
    step             INT NOT NULL CHECK (step >= 0),
    template         TEXT NOT NULL,
    due_at           TIMESTAMPTZ NOT NULL,
    status           TEXT NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('pending', 'queued', 'sent',
                                       'failed', 'skipped', 'cancelled')),
    queue_message_id UUID REFERENCES messages(id) ON DELETE SET NULL,
    error            TEXT NOT NULL DEFAULT '',
    sent_at          TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (recipient_id, step)
);
CREATE INDEX batch_followups_due_idx ON batch_followups (due_at)
    WHERE status IN ('pending', 'queued');
CREATE INDEX batch_followups_phone_idx
    ON batch_followups (customer_id, phone) WHERE status = 'pending';

-- Chat mirror me poll/voice bhi apne prakar se dikhenge.
ALTER TABLE chat_messages DROP CONSTRAINT chat_messages_type_check;
ALTER TABLE chat_messages ADD CONSTRAINT chat_messages_type_check
    CHECK (type IN ('text', 'image', 'video', 'document',
                    'audio', 'sticker', 'location',
                    'contact', 'reaction', 'unknown', 'poll', 'voice'));
