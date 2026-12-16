-- WapiX Charan 2 — media / group / status message (docs/architecture.md 4.1).
-- messages table ab sirf text nahi rakhti: kind batata hai message kaisa hai
-- (text, media, group, status). Media ke liye ya to media_url (customer ne
-- link diya, bhejne ke samay download hoga) ya media_path (upload ki gayi
-- file server ki disk par) — dono ek saath kabhi nahi.
-- Group message me to_phone me group JID (…@g.us) rehta hai; status me
-- 'status@broadcast'. text column caption ka kaam bhi karti hai.

ALTER TABLE messages
    ADD COLUMN kind       TEXT NOT NULL DEFAULT 'text'
               CHECK (kind IN ('text', 'media', 'group', 'status')),
    ADD COLUMN media_type TEXT NOT NULL DEFAULT ''
               CHECK (media_type IN ('', 'image', 'video', 'document', 'audio')),
    ADD COLUMN media_url  TEXT NOT NULL DEFAULT '',
    ADD COLUMN media_path TEXT NOT NULL DEFAULT '',
    ADD COLUMN file_name  TEXT NOT NULL DEFAULT '',
    ADD COLUMN mime_type  TEXT NOT NULL DEFAULT '';
