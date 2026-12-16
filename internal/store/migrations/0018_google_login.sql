-- Google login (16 Dec 2026, Lokesh ka order).
-- Customer "Continue with Google" se bhi aa sakta hai. Google ki
-- sthir pehchan (sub) yahan darj rehti hai taaki email badle tab
-- bhi wahi account khule. Password wala raasta waisa hi hai —
-- Google se bane account ka password_hash khali rehta hai.

ALTER TABLE customers
    ADD COLUMN IF NOT EXISTS google_sub TEXT;

-- Ek Google pehchan ek hi customer ki.
CREATE UNIQUE INDEX IF NOT EXISTS customers_google_sub_unique_idx
    ON customers (google_sub)
    WHERE google_sub IS NOT NULL AND google_sub <> '';
