-- WapiX performance index (14 Dec 2026 raat-bhar sudhaar).
--
-- Har index kisi asal query ke liye hai jo bina iske badi table
-- scan karti thi (store ke saare query padhkar tay kiya gaya):
--
--   messages status/queue : QueueCounts, Overview ke status count,
--       SweepStuckSending (status='sending'), ListAdminMessages ka
--       status/instance filter, ListQueuedInstanceIDs (queue worker
--       har chakkar poochta hai) aur ClaimNextMessage ka head.
--   webhook_deliveries    : status filter wali suchi ka pakka kram
--       (created_at + id) aur instance delete par SET NULL wala
--       FK scan.
--   auth_sessions         : password badalne par customer ke saare
--       session band karna, aur login par beete/band session ki
--       safai (DELETE ... OR revoked_at IS NOT NULL).
--   disconnect_logs       : LastDisconnects ka per-instance aakhri
--       record aur Overview ka pichhle 24 ghante wala count.
--   api_keys / instances  : instance delete par FK scan, aur
--       customer ke instance ki suchi ka kram.
--
-- Audit log (audit_log_created_idx) aur chat suchi
-- (chat_messages_chat_idx + unread partial index) pehle se sahi
-- index par hain — unke liye yahan kuch nahi juda.
--
-- Suraksha: sirf index judte hain aur kuch purane index hat-te
-- hain jo naye chaade index ke prefix the (dohra likhne ka kharcha
-- na bade). Koi column/data nahi badalta. Saare CREATE INDEX
-- IF NOT EXISTS hain. Migration ek transaction me chalti hai
-- (store.Migrate), isliye CREATE INDEX CONCURRENTLY yahan nahi
-- chal sakta — index bante samay table par likhne ka taala lagega;
-- table abhi chhoti hain, isliye ye theek hai. Table bahut badi
-- ho jayein to aage ke index migration runner se bahar
-- CONCURRENTLY lagane honge.

-- Retry/lease column ab tak sirf ensureMessageRetryColumns (Go)
-- jodta tha, koi migration nahi. Neeche ke queued index ko
-- next_attempt_at chahiye; naye DB par migration ke samay column
-- hoga hi nahi, isliye pehle yahin pakka kar do (purane DB par
-- pehle se hai — IF NOT EXISTS se kuch nahi hoga).
ALTER TABLE messages
    ADD COLUMN IF NOT EXISTS attempts INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ;

-- Kataar ka head: sirf 'queued' row. ListQueuedInstanceIDs
-- (instance_id par group, seq kram me next_attempt_at) aur
-- ClaimNextMessage (instance ka sabse purana queued + "usse purana
-- queued hai kya" wali jaanch) dono index-only/seek se chalte
-- hain; bheje ja chuke message is index me hain hi nahi, isliye
-- ye hamesha chhota rehta hai.
CREATE INDEX IF NOT EXISTS messages_queued_head_idx
    ON messages (instance_id, seq)
    INCLUDE (next_attempt_at)
    WHERE status = 'queued';

-- Status se khoj/ginti: QueueCounts aur Overview ke chaaro status
-- count index-only hote hain (pehle poori messages table scan
-- hoti thi, kyunki messages_queue_idx instance_id se shuru hota
-- hai). SweepStuckSending ke 'sending' row bhi yahin se milte
-- hain (wo hamesha gin-chune hote hain, claimed_at ki jaanch un
-- par heap se ho jati hai). Admin message suchi ka status filter
-- bhi naye-pehle kram me yahi deta hai.
CREATE INDEX IF NOT EXISTS messages_status_created_idx
    ON messages (status, created_at DESC, id DESC);

-- Ek instance ke message naye pehle: admin suchi ka instance
-- filter (pehle instance ke saare message sort hote the) aur
-- customer-filter par per-instance nested loop. status INCLUDE
-- nahi kiya — status har bhejne par badalta hai, INCLUDE hota to
-- har badlav par ye index bhi dobara likha jaata.
CREATE INDEX IF NOT EXISTS messages_instance_created_idx
    ON messages (instance_id, created_at DESC, id DESC);

-- messages_queue_idx (instance_id, status, seq) ka kaam ab upar
-- wale teen index karte hain: queued head partial index se,
-- status wali khoj status_created se, instance wali suchi
-- instance_created se. Dohra index har status badlav par likhne
-- ka kharcha deta, isliye hata diya.
DROP INDEX IF EXISTS messages_queue_idx;

-- Webhook delivery suchi status filter ke saath naye pehle:
-- purana index (status, created_at DESC) tha, id wala tie-break
-- na hone se barabar samay par sort lagta tha. Naya chaada index
-- wahi kram pakka deta hai; purana uska prefix tha, hata diya.
CREATE INDEX IF NOT EXISTS webhook_deliveries_status_created_idx
    ON webhook_deliveries (status, created_at DESC, id DESC);
DROP INDEX IF EXISTS webhook_deliveries_status_idx;

-- Instance delete hone par webhook_deliveries.instance_id SET
-- NULL hota hai — bina index ke poori delivery table scan hoti
-- thi. NULL wali row (instance ja chuka) index me nahi aati.
CREATE INDEX IF NOT EXISTS webhook_deliveries_instance_idx
    ON webhook_deliveries (instance_id)
    WHERE instance_id IS NOT NULL;

-- Password badalne/reset par customer ke chalu session band
-- karna (WHERE customer_id = ? AND revoked_at IS NULL) aur
-- customer delete par cascade — dono pehle auth_sessions scan
-- karte the. Band ho chuke session index me nahi rehte.
CREATE INDEX IF NOT EXISTS auth_sessions_customer_active_idx
    ON auth_sessions (customer_id)
    WHERE revoked_at IS NULL;

-- Har login par beete/band session ki safai:
-- DELETE ... WHERE expires_at < now() OR revoked_at IS NOT NULL.
-- expires_at wala hissa auth_sessions_expires_idx se milta tha,
-- revoked wala bina index ke poori table scan karata tha. Band
-- session safai ke baad bachte hi nahi, isliye ye partial index
-- hamesha chhota rehta hai.
CREATE INDEX IF NOT EXISTS auth_sessions_revoked_idx
    ON auth_sessions (revoked_at)
    WHERE revoked_at IS NOT NULL;

-- Instance delete par uski bandhi API key cascade se jaati hai —
-- api_keys.instance_id par index na hone se poori api_keys table
-- scan hoti thi. Saajha key (instance_id NULL) index me nahi.
CREATE INDEX IF NOT EXISTS api_keys_instance_idx
    ON api_keys (instance_id)
    WHERE instance_id IS NOT NULL;

-- Customer ke instance banne ke kram me (ListInstances) aur
-- usage ginati index-only. Purana instances_customer_idx iska
-- prefix tha, hata diya.
CREATE INDEX IF NOT EXISTS instances_customer_created_idx
    ON instances (customer_id, created_at, id);
DROP INDEX IF EXISTS instances_customer_idx;

-- LastDisconnects: har instance ka sabse taaza record
-- (ORDER BY created_at DESC, id DESC LIMIT 1 per instance).
-- Purana index id tie-break ke bina tha; naya chaada uska
-- superset hai, purana hata diya.
CREATE INDEX IF NOT EXISTS disconnect_logs_instance_created_idx
    ON disconnect_logs (instance_id, created_at DESC, id DESC);
DROP INDEX IF EXISTS disconnect_logs_instance_idx;

-- Chat suchi (ListChats) ab chats table se chalti hai: har chat
-- ke liye LATERAL se sirf aakhri message uth-ta hai, poora
-- itihaas nahi padha jaata. Iske liye har chat_messages wali
-- chat ka chats me record hona zaroori hai — code me har insert
-- (InsertChatMessage, Enqueue ka mirror) usi transaction me
-- chats upsert karta hai; phir bhi purane data me koi chat reh
-- gayi ho to yahan bhar do, warna wo suchi se gayab ho jayegi.
INSERT INTO chats (instance_id, chat_jid, is_group)
SELECT DISTINCT instance_id, chat_jid, chat_jid LIKE '%@g.us'
FROM chat_messages
ON CONFLICT (instance_id, chat_jid) DO NOTHING;

-- Overview ka "pichhle 24 ghante me kitne kataav" count
-- (WHERE created_at >= now() - 24h) — upar wala index
-- instance_id se shuru hota hai, samay se khoj nahi sakta tha,
-- isliye poora disconnect log scan hota tha.
CREATE INDEX IF NOT EXISTS disconnect_logs_created_idx
    ON disconnect_logs (created_at DESC, id DESC);
