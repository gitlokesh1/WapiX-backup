-- Webhook dropped event ka saaf schema (14 Dec 2026 raat-bhar
-- sudhaar, wave 8).
--
-- Ab tak kataar (pool) bharne par gira event bandhe roop me
-- rakha jaata tha: status='failed', attempts=0 aur
-- last_error='dropped: queue_full event_id=<uuid>', kyunki
-- status CHECK (0005) me 'dropped' tha hi nahi aur event_id ka
-- column bhi nahi tha. Suchi padhte samay code use
-- status='dropped' + karan + event_id me badalta tha.
--
-- Ab: event_id ka apna column (aam delivery record me bhi
-- bharta hai, taaki panel ka record customer ko gaye event_id
-- se milaya ja sake), status CHECK me 'dropped', aur purane
-- bandhe record ka backfill (status='dropped', event_id column
-- me, last_error me sirf karan — jaise 'queue_full').
--
-- Suraksha: migration ek transaction me chalti hai
-- (store.Migrate) aur schema_migrations ki wajah se ek hi baar
-- lagti hai; phir bhi har kadam dobara chalne par surakshit hai
-- (IF NOT EXISTS, constraint pehle hata kar dobara, backfill
-- sirf bandhe roop wali row par). Fresh DB par kram 0005 ke
-- baad yahi hai, isliye table/column hamesha maujood honge.

ALTER TABLE webhook_deliveries
    ADD COLUMN IF NOT EXISTS event_id TEXT;

-- event_id se khoj (customer ka event_id dekar record dhoondhna).
-- Khali (purane) record index me nahi aate.
CREATE INDEX IF NOT EXISTS webhook_deliveries_event_id_idx
    ON webhook_deliveries (event_id)
    WHERE event_id IS NOT NULL;

-- Purana status CHECK hatao. 0005 me wo bina naam ke inline tha,
-- isliye PostgreSQL ne naam khud diya tha
-- (webhook_deliveries_status_check) — par naam par bharosa karne
-- ke bajaye status wala CHECK constraint jo bhi ho, wahi hatao,
-- taaki live DB par naam kuch aur nikle to bhi migration na
-- toote. Dobara chalne par naya wala constraint hatkar waisa hi
-- dobara ban jaata hai.
DO $$
DECLARE
    c TEXT;
BEGIN
    FOR c IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'webhook_deliveries'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%status%'
    LOOP
        EXECUTE format(
            'ALTER TABLE webhook_deliveries DROP CONSTRAINT %I', c);
    END LOOP;
END $$;

ALTER TABLE webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_status_check
    CHECK (status IN ('pending', 'delivered', 'failed', 'dropped'));

-- Backfill: purane bandhe record
-- (status='failed', attempts=0,
--  last_error='dropped: <karan> event_id=<uuid>')
-- asal roop me badlo. attempts=0 ki shart asal asafal delivery
-- ko bachati hai (uski koshish hui hoti hai). 'dropped: ' 9
-- akshar hai, isliye karan 10ve akshar se shuru hota hai aur
-- pehle khali sthan par khatm. event_id na ho to NULL rehta
-- hai. updated_at jaan-boojhkar nahi badla — record ka asal
-- samay wahi rahe.
UPDATE webhook_deliveries
SET status = 'dropped',
    event_id = COALESCE(event_id,
        NULLIF(substring(last_error FROM 'event_id=([^ ]+)'), '')),
    last_error = COALESCE(
        NULLIF(split_part(substring(last_error FROM 10), ' ', 1), ''),
        'queue_full')
WHERE status = 'failed'
  AND attempts = 0
  AND last_error LIKE 'dropped: %';
