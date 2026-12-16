-- Message cancel + webhook replay ka aadhaar (14 Dec 2026
-- raat-bhar sudhaar, wave 9).
--
-- 1. Customer kataar me khada (queued) message cancel kar sakta
--    hai aur asafal (failed) ko dobara kataar me daal sakta hai.
--    Cancel ke liye messages.status me naya moolya 'cancelled'
--    chahiye (0001 ka CHECK sirf queued/sending/sent/failed
--    maanta tha). Chat mirror (chat_messages, 0007) ka status bhi
--    queue ke saath chalta hai, isliye wahan bhi 'cancelled'.
-- 2. Webhook delivery replay ke liye asal payload record me
--    rakhna padega — ab tak sirf event/url/status/event_id tha,
--    isliye giri/asafal delivery dobara bhejna mumkin nahi tha.
--    payload TEXT hai; code 64KB se bada payload store nahi
--    karta (NULL rehta hai, replay par saaf 409 milta hai).
--    Purane record ka payload NULL rahega.
--
-- Suraksha: migration ek transaction me chalti hai
-- (store.Migrate) aur schema_migrations ki wajah se ek hi baar
-- lagti hai; phir bhi har kadam dobara chalne par surakshit hai
-- (IF NOT EXISTS, constraint pehle hata kar dobara). Constraint
-- ka naam bina naam wale inline CHECK par PostgreSQL khud deta
-- hai — naam par bharosa karne ke bajaye status wala CHECK jo
-- bhi ho wahi hatao (0010 wala tareeka), taaki live DB par naam
-- kuch aur nikle to bhi migration na toote. Dhyaan: messages par
-- doosre CHECK bhi ho sakte hain (jaise attempts) — sirf wahi
-- hatao jiske paribhasha me 'queued' aata ho, taaki doosra
-- constraint galti se na ude.

DO $$
DECLARE
    c TEXT;
BEGIN
    FOR c IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'messages'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%status%'
          AND pg_get_constraintdef(oid) LIKE '%queued%'
    LOOP
        EXECUTE format(
            'ALTER TABLE messages DROP CONSTRAINT %I', c);
    END LOOP;
END $$;

ALTER TABLE messages
    ADD CONSTRAINT messages_status_check
    CHECK (status IN ('queued', 'sending', 'sent', 'failed',
                      'cancelled'));

DO $$
DECLARE
    c TEXT;
BEGIN
    FOR c IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'chat_messages'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%status%'
          AND pg_get_constraintdef(oid) LIKE '%received%'
    LOOP
        EXECUTE format(
            'ALTER TABLE chat_messages DROP CONSTRAINT %I', c);
    END LOOP;
END $$;

ALTER TABLE chat_messages
    ADD CONSTRAINT chat_messages_status_check
    CHECK (status IN ('received', 'queued', 'sending', 'sent',
                      'failed', 'cancelled'));

ALTER TABLE webhook_deliveries
    ADD COLUMN IF NOT EXISTS payload TEXT;
