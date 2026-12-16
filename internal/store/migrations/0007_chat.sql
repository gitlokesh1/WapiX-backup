-- WapiX Virtual WhatsApp chat — chat_messages + chats.
--
-- chat_messages har chat ka itihaas hai: aane wala message (direction
-- 'in', status 'received') aur API se bheja gaya message (direction
-- 'out', queue ka mirror — status queued/sending/sent/failed queue ke
-- saath-saath badalta hai). Status (story) chat me kabhi nahi aata.
-- queue_message_id mirror ko messages (queue) wali row se jodta hai;
-- queue row hate to mirror bacha rehta hai (SET NULL), itihaas nahi udta.
-- media_path mediaDir ke saapeksh raasta hai (chat/<file>); khaali matlab
-- media file server par nahi hai (download fail / bahut bada / sirf URL).
-- read_at sirf aane wale par lagta hai — unread ginati wahi se banti hai.
-- seq pakka kram hai (created_at par barabari ho sakti hai); pagination
-- (before_id/after_id) isi par chalti hai.
--
-- chats chat ka naam rakhti hai: 1-1 chat me bhejne wale ka push name,
-- group me group ka naam (ListGroups se bharta hai). Naam na mile to
-- khaali rehta hai — panel number/JID dikhayega.

CREATE TABLE chats (
    instance_id UUID NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    chat_jid    TEXT NOT NULL,
    name        TEXT NOT NULL DEFAULT '',
    is_group    BOOLEAN NOT NULL DEFAULT false,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (instance_id, chat_jid)
);

CREATE TABLE chat_messages (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    seq              BIGINT GENERATED ALWAYS AS IDENTITY,
    instance_id      UUID NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    chat_jid         TEXT NOT NULL,
    direction        TEXT NOT NULL CHECK (direction IN ('in', 'out')),
    from_jid         TEXT NOT NULL DEFAULT '',
    to_jid           TEXT NOT NULL DEFAULT '',
    type             TEXT NOT NULL DEFAULT 'text'
                     CHECK (type IN ('text', 'image', 'video', 'document',
                                     'audio', 'sticker', 'location',
                                     'contact', 'reaction', 'unknown')),
    text             TEXT NOT NULL DEFAULT '',
    caption          TEXT NOT NULL DEFAULT '',
    file_name        TEXT NOT NULL DEFAULT '',
    mime_type        TEXT NOT NULL DEFAULT '',
    media_path       TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'received'
                     CHECK (status IN ('received', 'queued', 'sending',
                                       'sent', 'failed')),
    wa_message_id    TEXT NOT NULL DEFAULT '',
    push_name        TEXT NOT NULL DEFAULT '',
    queue_message_id UUID REFERENCES messages(id) ON DELETE SET NULL,
    read_at          TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX chat_messages_seq_unique_idx ON chat_messages (seq);

-- Chat suchi aur ek chat ka itihaas — dono isi index se chalte hain.
CREATE INDEX chat_messages_chat_idx
    ON chat_messages (instance_id, chat_jid, seq DESC);

-- Unread ginati ke liye: sirf bina-padhe aane wale message.
CREATE INDEX chat_messages_unread_idx
    ON chat_messages (instance_id, chat_jid)
    WHERE direction = 'in' AND read_at IS NULL;

-- Ek hi WhatsApp message dobara deliver ho jaye to chat me do baar
-- na aaye (aane wale par; jaane wale ka wa_message_id baad me bharta
-- hai, isliye shart direction='in' ki hai).
CREATE UNIQUE INDEX chat_messages_in_wa_unique_idx
    ON chat_messages (instance_id, chat_jid, wa_message_id)
    WHERE direction = 'in' AND wa_message_id <> '';

-- Queue mirror ki pehchan — status sync isi se hota hai.
CREATE UNIQUE INDEX chat_messages_queue_unique_idx
    ON chat_messages (queue_message_id)
    WHERE queue_message_id IS NOT NULL;
