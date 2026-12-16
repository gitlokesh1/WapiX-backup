-- WapiX Special Features Wave 2: batch vistaar.
--
-- batches par naye status: 'scheduled' (scheduled_at se pehle nahi
-- chalega) aur 'stopped' (fail percent badhne par auto-stop;
-- stop_reason me karan). wait_reason batata hai batch abhi kyun
-- ruka hai (quiet_hours / hourly_limit / daily_limit) — dashboard
-- ke liye, khali matlab ruka nahi hai.
--
-- Wave 2 settings (quiet_hours, hourly/daily limit, preset,
-- instance_ids rotation, media/media_urls, links, sequence,
-- auto_delete, retry, auto_stop) extra_settings JSONB me hain —
-- Wave 1 ke column wale settings waise hi rehte hain, jawab me
-- dono milkar poori settings banti hai. scheduled_at alag column
-- hai taaki worker query samay se chhan sake.
--
-- batch_recipients par: instance_id (rotation se mila number;
-- instance hate to SET NULL, report bachi rehti hai), attempts
-- (retry ginati), next_attempt_at (retry delay ka samay),
-- seq_step (sequence ka kaun sa kadam chal raha hai — restart par
-- wahin se), media_url/media_type (rotation se chuna media,
-- retry par wahi jayega).
--
-- batch_auto_deletes: bheje message ko auto_delete_seconds ke
-- baad delete-for-everyone (revoke) karne ka pakka record.
-- status pending / done / failed; fail par attempts ke saath
-- dobara koshish hoti hai, aakhri fail error me darj rehta hai —
-- chup-chaap gayab nahi hota. Restart ke baad bhi due row worker
-- utha leta hai.

ALTER TABLE batches DROP CONSTRAINT batches_status_check;
ALTER TABLE batches ADD CONSTRAINT batches_status_check
    CHECK (status IN ('running', 'paused', 'completed', 'cancelled',
                      'scheduled', 'stopped'));

ALTER TABLE batches
    ADD COLUMN scheduled_at   TIMESTAMPTZ,
    ADD COLUMN stop_reason    TEXT NOT NULL DEFAULT '',
    ADD COLUMN wait_reason    TEXT NOT NULL DEFAULT '',
    ADD COLUMN extra_settings JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE INDEX batches_scheduled_idx ON batches (scheduled_at)
    WHERE status = 'scheduled';

ALTER TABLE batch_recipients
    ADD COLUMN instance_id     UUID REFERENCES instances(id) ON DELETE SET NULL,
    ADD COLUMN attempts        INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    ADD COLUMN next_attempt_at TIMESTAMPTZ,
    ADD COLUMN seq_step        INT NOT NULL DEFAULT 0 CHECK (seq_step >= 0),
    ADD COLUMN media_url       TEXT NOT NULL DEFAULT '',
    ADD COLUMN media_type      TEXT NOT NULL DEFAULT '';

CREATE TABLE batch_auto_deletes (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id      UUID NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
    instance_id   UUID NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    phone         TEXT NOT NULL,
    wa_message_id TEXT NOT NULL,
    delete_at     TIMESTAMPTZ NOT NULL,
    status        TEXT NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'done', 'failed')),
    attempts      INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    error         TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX batch_auto_deletes_due_idx
    ON batch_auto_deletes (delete_at) WHERE status = 'pending';
