-- API key ka aakhri istemal (14 Dec 2026 raat-bhar sudhaar).
--
-- Customer ko dashboard me dikhna chahiye ki kaunsi key asal me
-- chal rahi hai aur kaunsi band padi hai — purani/anjaan key
-- band karne ka faisla isi se hota hai. last_used_at NULL matlab
-- key kabhi istemal nahi hui (ya is column se pehle ki hai).
--
-- Har request par likhna mehnga hoga, isliye store ka
-- TouchAPIKeyLastUsed 5 minute ki throttle ke saath likhta hai
-- (last_used_at 5 minute se purana ho tabhi UPDATE). Index ki
-- zaroorat nahi — khoj hamesha key ki id (PK) se hoti hai.
-- Idempotent hai: IF NOT EXISTS.
ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ;
