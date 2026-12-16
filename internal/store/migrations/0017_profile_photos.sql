-- Profile photo (15 Dec 2026, Lokesh ka order).
--
-- Instance ke avatar par photo lag sakti hai; grahak ki apni
-- profile photo bhi wahi vyavastha rakhti hai. Photo hamesha
-- server par chhoti (512x512 JPEG) karke rakhi jaati hai, isliye
-- BYTEA me kuch das KB hi rehte hain. Photo na ho to teeno
-- column khali — dashboard akshar wala avatar dikhata hai.

ALTER TABLE instances
    ADD COLUMN IF NOT EXISTS profile_photo BYTEA,
    ADD COLUMN IF NOT EXISTS profile_photo_mime TEXT,
    ADD COLUMN IF NOT EXISTS profile_photo_updated_at TIMESTAMPTZ;

ALTER TABLE customers
    ADD COLUMN IF NOT EXISTS profile_photo BYTEA,
    ADD COLUMN IF NOT EXISTS profile_photo_mime TEXT,
    ADD COLUMN IF NOT EXISTS profile_photo_updated_at TIMESTAMPTZ;
