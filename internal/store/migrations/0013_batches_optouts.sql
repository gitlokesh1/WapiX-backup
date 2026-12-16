-- WapiX Special Features Wave 1: batch (bulk) bhejna + opt-out suchi.
--
-- batches ek bulk kaam hai: ek instance se kai numberon par text
-- rotation (messages baari-baari) ke saath. Settings column me hain
-- (typing/delay/batch_size/rest/check/dedupe) taaki worker bina JSON
-- khole padh sake; messages JSONB array hai (template suchi).
-- status: running / paused / completed / cancelled. estimate_seconds
-- banne ke samay ka anumaan hai (pending ginati par).
--
-- batch_recipients har paane wala hai: status pending / sending /
-- sent / failed / skipped. skipped ke karan error me machine code
-- hai (opted_out / duplicate / invalid_phone / not_on_whatsapp /
-- cancelled) taaki dashboard teenon bhasha me dikha sake.
-- rendered_text claim ke samay bharta hai (rotation + {{vars}} ke
-- baad ka asal text) — restart par wahi text jayega, rotation
-- dobara nahi ghumega. queue_message_id maujooda messages kataar
-- ki row se jodta hai; queue row hate to SET NULL, report bachi
-- rehti hai. seq pakka kram hai.
--
-- optouts customer ke hisaab se hai (instance ke hisaab se nahi):
-- ek number ne STOP bheja to customer ke kisi bhi instance se use
-- batch message nahi jayega. source: manual (dashboard/API se
-- joda) ya stop (aane wala "STOP" message). phone sirf ank
-- (desh-code samet) — normalize store parat karti hai.

CREATE TABLE batches (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id       UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    instance_id       UUID NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    name              TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'running'
                      CHECK (status IN ('running', 'paused', 'completed', 'cancelled')),
    messages          JSONB NOT NULL DEFAULT '[]'::jsonb,
    typing_seconds    INT NOT NULL DEFAULT 0 CHECK (typing_seconds >= 0),
    delay_min_seconds INT NOT NULL DEFAULT 0 CHECK (delay_min_seconds >= 0),
    delay_max_seconds INT NOT NULL DEFAULT 0 CHECK (delay_max_seconds >= 0),
    batch_size        INT NOT NULL DEFAULT 0 CHECK (batch_size >= 0),
    rest_seconds      INT NOT NULL DEFAULT 0 CHECK (rest_seconds >= 0),
    check_numbers     BOOLEAN NOT NULL DEFAULT false,
    dedupe            BOOLEAN NOT NULL DEFAULT false,
    estimate_seconds  INT NOT NULL DEFAULT 0 CHECK (estimate_seconds >= 0),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at      TIMESTAMPTZ
);

CREATE INDEX batches_customer_idx ON batches (customer_id, created_at DESC);
CREATE INDEX batches_runnable_idx ON batches (status) WHERE status = 'running';

CREATE TABLE batch_recipients (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    seq              BIGINT GENERATED ALWAYS AS IDENTITY,
    batch_id         UUID NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
    phone            TEXT NOT NULL,
    name             TEXT NOT NULL DEFAULT '',
    vars             JSONB NOT NULL DEFAULT '{}'::jsonb,
    status           TEXT NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('pending', 'sending', 'sent', 'failed', 'skipped')),
    error            TEXT NOT NULL DEFAULT '',
    rendered_text    TEXT NOT NULL DEFAULT '',
    queue_message_id UUID REFERENCES messages(id) ON DELETE SET NULL,
    sent_at          TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX batch_recipients_seq_unique_idx ON batch_recipients (seq);
CREATE INDEX batch_recipients_batch_idx ON batch_recipients (batch_id, seq);
CREATE INDEX batch_recipients_status_idx ON batch_recipients (batch_id, status);

CREATE TABLE optouts (
    customer_id UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    phone       TEXT NOT NULL,
    source      TEXT NOT NULL DEFAULT 'manual'
                CHECK (source IN ('manual', 'stop')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (customer_id, phone)
);
