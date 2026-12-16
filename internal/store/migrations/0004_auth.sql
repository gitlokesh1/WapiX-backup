-- WapiX Charan 6 — proper login system, alag-alag (13 Dec 2026).
-- Customer email+password se signup/login karega; admin ka raasta
-- bilkul alag hai (admins table). API key wala raasta jaisa tha
-- waisa hi rahega — customer ka software key se chalega, dashboard
-- login session se.
--
-- Migration surakshit hai: sirf naye column/table judte hain, purana
-- data (customer, instance, session, key) bilkul nahi chheda jaata.
-- Purane customer ke email/password khali rahenge — wo API key se
-- chalte rahenge, ya admin unke liye email laga sakega.

ALTER TABLE customers
    ADD COLUMN email TEXT,
    ADD COLUMN password_hash TEXT;

-- Ek email ek hi customer ka — bade/chhote akshar ka farak nahi.
CREATE UNIQUE INDEX customers_email_unique_idx
    ON customers (lower(email))
    WHERE email IS NOT NULL AND email <> '';

-- Admin: customer se bilkul alag pehchan. Pehla admin env
-- (WAPIX_ADMIN_EMAIL + WAPIX_ADMIN_PASSWORD) se banta hai.
CREATE TABLE admins (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email         TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX admins_email_unique_idx ON admins (lower(email));

-- Login session: asal token kabhi DB me nahi, sirf sha256 hash
-- (API key wali hi paddhati). kind batata hai session customer ka
-- hai ya admin ka; dono me se ek hi bandha hoga. Logout par
-- revoked_at lag jata hai, samay-seema ke baad session bekaar hai.
CREATE TABLE auth_sessions (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    token_hash  TEXT NOT NULL UNIQUE,
    kind        TEXT NOT NULL CHECK (kind IN ('customer', 'admin')),
    customer_id UUID REFERENCES customers(id) ON DELETE CASCADE,
    admin_id    UUID REFERENCES admins(id) ON DELETE CASCADE,
    expires_at  TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at  TIMESTAMPTZ,
    CHECK ((kind = 'customer' AND customer_id IS NOT NULL AND admin_id IS NULL)
        OR (kind = 'admin' AND admin_id IS NOT NULL AND customer_id IS NULL))
);

CREATE INDEX auth_sessions_expires_idx ON auth_sessions (expires_at);
