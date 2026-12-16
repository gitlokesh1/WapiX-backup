-- Message idempotency (14 Dec 2026 raat-bhar sudhaar, wave 10).
--
-- Customer API se message bhejte samay apni idempotency key de
-- sakta hai (jaise uske order ki id). Network kata ya jawab na
-- mila aur customer ne wahi request dobara bheji, to doosra
-- message kataar me nahi jaana chahiye — pehla wala hi wapas
-- milna chahiye, warna ek hi graahak ko do baar message jayega.
--
-- idempotency_key NULL matlab customer ne key nahi di (purane
-- message aur bina key wale naye message) — unpar koi rok nahi,
-- har baar naya message banta hai. Isiliye unique index partial
-- hai (WHERE idempotency_key IS NOT NULL): key wali row ek
-- instance par ek hi baar, bina key wali kitni bhi. Key instance
-- ke hisaab se hai — do instance ek hi key istemal kar sakte
-- hain, takraav nahi.
--
-- store.EnqueueIdempotent isi index par ON CONFLICT DO NOTHING
-- karke race-surakshit hai: do ek-saath aayi requeston me ek
-- row banegi, doosri ko wahi purani row replay me milegi.
--
-- Suraksha: migration ek transaction me chalti hai
-- (store.Migrate) aur schema_migrations ki wajah se ek hi baar
-- lagti hai; phir bhi har kadam dobara chalne par surakshit hai
-- (IF NOT EXISTS).

ALTER TABLE messages
    ADD COLUMN IF NOT EXISTS idempotency_key TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS messages_instance_idempotency_key_idx
    ON messages (instance_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
