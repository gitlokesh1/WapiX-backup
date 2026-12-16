-- WapiX Charan 3 — billing/plan dhancha (docs/architecture.md, Section 6).
-- Payment gateway abhi nahi hai; subscription ki sthiti aur taarikhein
-- yahin darj hongi, plan admin badlega. Purane customer active rahenge
-- (koi taarikh nahi = subscription khatm nahi hoti).
ALTER TABLE customers
    ADD COLUMN subscription_status TEXT NOT NULL DEFAULT 'active',
    ADD COLUMN subscription_ends_at TIMESTAMPTZ,
    ADD COLUMN grace_ends_at TIMESTAMPTZ;
