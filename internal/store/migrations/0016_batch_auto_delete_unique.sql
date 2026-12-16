-- Batch auto-delete dedupe (15 Dec 2026 backend jaanch).
--
-- Restart ki khidki me wahi sent message dobara dikh sakta tha
-- (message kataar me sent, recipient finish darj nahi hua) aur
-- worker uska doosra auto-delete record bana deta tha. Pehla
-- revoke message delete kar deta, doosra fail hokar retry ke
-- baad jhoothi 'failed' entry chhodta tha.
--
-- Pehle maujooda duplicate saaf karo (done wala bache, warna
-- sabse purana), phir ek message = ek record ka unique index.
-- ScheduleBatchAutoDelete ON CONFLICT DO NOTHING use karta hai.

DELETE FROM batch_auto_deletes a
USING (
    SELECT id,
           row_number() OVER (
               PARTITION BY batch_id, wa_message_id
               ORDER BY (status = 'done') DESC, created_at ASC, id ASC
           ) AS rn
    FROM batch_auto_deletes
) d
WHERE a.id = d.id AND d.rn > 1;

CREATE UNIQUE INDEX IF NOT EXISTS batch_auto_deletes_message_unique_idx
    ON batch_auto_deletes (batch_id, wa_message_id);
