# WapiX API

Reference for the customer REST API. The running server also serves an
interactive version at `/docs` and the machine-readable OpenAPI spec
at `/api/v1/openapi.json`; if this file and the spec ever disagree, the
spec is what the server actually does. Design background is in
[architecture.md](architecture.md).

All endpoints below are under `/api/v1`. In examples, `$BASE` is your
server address, for example `https://wapix.example.com`.

## Error language

Error messages come in English, हिन्दी and 中文. Send
`Accept-Language: hi` (or `en` / `zh`), or an `X-WapiX-Language: hi`
header; without either, errors are in English. The dashboard sends the
language the customer picked.

```bash
curl $BASE/api/v1/instances -H "Authorization: Bearer $API_KEY" \
  -H 'Accept-Language: zh'
# on error: {"error":"..."} in that language
```

Some errors also carry a stable `code` field (for example
`signup_disabled`). Branch on the code, not on the message text.

## Authentication

### Accounts and sessions (dashboard)

```bash
# New account (Starter plan; you are logged in right away)
curl -X POST $BASE/api/v1/auth/signup -H 'Content-Type: application/json' \
  -d '{"name":"Your business","email":"you@example.com","password":"at-least-8-chars"}'

# Log in
curl -X POST $BASE/api/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","password":"at-least-8-chars"}'

# Open the dashboard with an API key instead of a password
curl -X POST $BASE/api/v1/auth/key -H 'Content-Type: application/json' \
  -d '{"key":"wapix_..."}'

# Who am I / log out
curl $BASE/api/v1/auth/me -H "Authorization: Bearer $SESSION_TOKEN"
curl -X POST $BASE/api/v1/auth/logout -H "Authorization: Bearer $SESSION_TOKEN"

# Change your own password (dashboard session only, not an API key).
# Other sessions are closed; API keys are revoked only if asked.
curl -X POST $BASE/api/v1/auth/change-password \
  -H "Authorization: Bearer $SESSION_TOKEN" -H 'Content-Type: application/json' \
  -d '{"current_password":"old-password","new_password":"new-password","revoke_api_keys":false}'

# Change your display name (dashboard session only; 1-80 characters,
# otherwise 400 with code "name_invalid")
curl -X PATCH $BASE/api/v1/auth/profile \
  -H "Authorization: Bearer $SESSION_TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"Your business"}'

# Service status, no login needed: whether signup is open and whether
# maintenance mode is on
curl $BASE/api/v1/public/status
# {"signup_enabled":true,"maintenance_mode":false}
```

Signup returns `201`, login `200`. A login returns a `session_token`
(`wxs_...`), also set as an HttpOnly cookie. Sessions last 7 days and
only the token's hash is stored. Passwords need at least 8 characters
and are stored as bcrypt hashes. Repeated failed logins are rate
limited (10 attempts per email and IP in 15 minutes). A session only
ever sees its own account's instances, plan and keys.

Signup can be switched off by the service operator; signup then
returns `403` with code `signup_disabled`. During maintenance mode,
customer logins and customer API routes return `503` with code
`maintenance_mode`.

If the operator has set an announcement, logged-in customers get it
from `GET /api/v1/announcement`: `{title, body, active:true}`, or
`{active:false}` when there is none.

### API keys

Your software should use an API key, sent as
`Authorization: Bearer wapix_...`. Keys are managed with a dashboard
session or an account-level key:

| Task | Endpoint |
|---|---|
| Create a key (optionally scoped to one instance) | `POST /api/v1/api-keys` |
| List keys | `GET /api/v1/api-keys` |
| Revoke a key | `DELETE /api/v1/api-keys/{id}` |

```bash
# Account-level key
curl -X POST $BASE/api/v1/api-keys \
  -H "Authorization: Bearer $SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name": "CRM server"}'

# Key limited to one instance
curl -X POST $BASE/api/v1/api-keys \
  -H "Authorization: Bearer $SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name": "Shop software", "instance_id": "<instance-id>"}'
```

Creation returns `201` and the full key exactly once — store it
immediately; only its hash is kept on the server:

```json
{
  "id": "<key-id>",
  "customer_id": "<customer-id>",
  "name": "CRM server",
  "prefix": "wapix_ab12",
  "instance_id": null,
  "revoked_at": null,
  "last_used_at": null,
  "created_at": "2026-12-13T10:00:00Z",
  "key": "wapix_<full-key-shown-once>"
}
```

`GET /api/v1/api-keys` returns `{"api_keys":[...]}` with the same
fields except `key` (only `prefix`). `last_used_at` is when the key
was last used, `null` if never; it is refreshed at most every
5 minutes. Revoking returns `{"status":"revoked"}` and the key stops
working at once. An instance-scoped key cannot create, list or revoke
keys (`403`), and can only touch its own instance.

Default limits are 120 API requests and 30 messages per minute per
customer, unless the operator has set different limits for the
account.

## Plans and subscription

Plans differ only in how many instances (linked numbers) are allowed:
`starter` 1, `growth` 5, `business` 20, with custom limits above that
arranged with the operator. Subscription states:

- `active` — normal.
- `grace` — the subscription ended without renewal; a 7-day grace
  period runs from the end date. Existing instances keep sending, but
  new instances cannot be created.
- `suspended` / `cancelled` — sending, linking, new instances, new API
  keys, webhooks, checkpoints, groups and number checks all stop with
  `403` and a reason. Login, reading, and delete/revoke/logout keep
  working. Queued messages are held, not deleted.

Pricing is not set yet and there is no payment checkout; plan changes
are arranged directly with the operator.

```bash
# Your plan and usage (account key or session; scoped key gets 403)
curl $BASE/api/v1/billing/me -H "Authorization: Bearer $API_KEY"
```

```json
{
  "id": "<customer-id>", "name": "Your business", "email": "you@example.com",
  "plan": "growth", "instance_limit": 5, "plan_instance_limit": 5,
  "custom_instance_limit": null,
  "instances_used": 2, "instances_connected": 0,
  "subscription_status": "active",
  "subscription_ends_at": "2027-01-31T00:00:00Z", "grace_ends_at": "2027-02-07T00:00:00Z",
  "created_at": "2026-12-13T10:00:00Z",
  "plans": [
    {"id": "starter", "name": "Starter", "instance_limit": 1},
    {"id": "growth", "name": "Growth", "instance_limit": 5},
    {"id": "business", "name": "Business", "instance_limit": 20}
  ]
}
```

## Instances

| Task | Endpoint |
|---|---|
| Create / list instances | `POST` · `GET /api/v1/instances` |
| Get one instance (state, phone, last disconnect reason) | `GET /api/v1/instances/{id}` |
| Rename (`{"name": "..."}`, 1–80 characters; scoped key `403`; works while suspended/cancelled) | `PATCH /api/v1/instances/{id}` |
| Profile photo: get / set (multipart `file`, JPEG/PNG up to 8 MB, stored at 512×512) / remove; scoped key cannot change it | `GET` · `POST` · `DELETE /api/v1/instances/{id}/profile-photo` |
| Link a number (QR code or pairing code) | `POST /api/v1/instances/{id}/link` |
| Disconnect without unlinking (scoped key `403`; works while suspended/cancelled) | `POST /api/v1/instances/{id}/disconnect` |
| Restart: disconnect and reconnect (not linked: `409`; scoped key `403`; blocked while suspended/cancelled) | `POST /api/v1/instances/{id}/restart` |
| Unlink the number (the slot, keys and settings stay) | `POST /api/v1/instances/{id}/logout` |
| Delete the instance | `DELETE /api/v1/instances/{id}` |

Request and response fields for each endpoint, with examples you can
run from the page, are in the `/docs` reference on the server.

## Sending, message log and usage

| Task | Endpoint |
|---|---|
| Text message | `POST /api/v1/instances/{id}/messages/text` |
| Media message (URL or file upload, with caption) | `POST /api/v1/instances/{id}/messages/media` |
| Group message | `POST /api/v1/instances/{id}/messages/group` |
| Status post (text or photo/video) | `POST /api/v1/instances/{id}/status` |
| One message's status | `GET /api/v1/messages/{id}` |
| Cancel a queued message | `POST /api/v1/messages/{id}/cancel` |
| Re-queue a failed/cancelled message | `POST /api/v1/messages/{id}/retry` |
| Your sent messages | `GET /api/v1/messages` |
| Usage counts | `GET /api/v1/usage` |
| Is a number on WhatsApp (one, or up to 100 at once) | `GET` · `POST /api/v1/instances/{id}/check-number` |
| List groups / create a group | `GET` · `POST /api/v1/instances/{id}/groups` |
| Group members; add/remove participants | `GET /api/v1/instances/{id}/groups/{groupId}/members` · `POST .../participants` |
| Group invite link; reset it | `GET /api/v1/instances/{id}/groups/{groupId}/invite-link` · `POST .../invite-link/reset` |

Messages go through a rate-controlled queue; the send endpoints return
`202` with a message ID. Cancel only works on a `queued` message
(otherwise `409` `message_not_cancellable`), retry only on
`failed`/`cancelled` (`409` `message_not_retryable`). While the
subscription is suspended or cancelled, cancel still works; retry does
not.

The three send endpoints accept an optional `Idempotency-Key` header
so a retried request does not send twice. The key is 1–128 printable
ASCII characters without spaces; an invalid key returns `400` with
code `invalid_idempotency_key`. Repeating the same key on the same
instance returns the original response (`202`, same `message_id`) with
an `Idempotent-Replay: true` header instead of creating a new message.
Keys are counted per instance; generate a fresh one (for example a
UUID) for each real message.

`GET /api/v1/messages` lists your queued/sent messages, newest first.
Filters: `instance_id`, `status`
(`queued`/`sending`/`sent`/`failed`/`cancelled`), `q` (search by
recipient number), `limit`, `offset`. Response:
`{"messages":[{id, instance_id, instance_name, to, kind, status, error, created_at, sent_at}], "total": N}`.
An instance-scoped key sees only its own instance's messages.

`GET /api/v1/usage` returns message counts for `last_24h`,
`last_7_days`, `last_30_days` and `all_time`, each
`{total, queued, sending, sent, failed, cancelled}`, plus an
`instances` list with each instance's `last_30_days` breakdown
(`{instance_id, instance_name, last_30_days}`).

## Bulk batches (Special Features)

Batches send to many recipients with rotation, delays, rests, quiet
hours and limits. The dashboard's Special Features screen is the
easiest way to set one up; the same operations exist in the API:

| Task | Endpoint |
|---|---|
| Create / list batches | `POST` · `GET /api/v1/batches` |
| Estimate a batch before starting | `POST /api/v1/batches/estimate` |
| Send a test message for a batch setup | `POST /api/v1/batches/test` |
| Get / update a batch | `GET` · `PATCH /api/v1/batches/{id}` |
| Pause / resume / cancel / copy | `POST /api/v1/batches/{id}/pause` · `/resume` · `/cancel` · `/copy` |
| Approve a batch that needs approval | `POST /api/v1/batches/{id}/approve` |
| Report (CSV), link clicks, audit trail | `GET /api/v1/batches/{id}/report.csv` · `/clicks` · `/audit` |
| Saved presets | `GET` · `POST` · `DELETE /api/v1/batch-presets` |
| Opt-out list (STOP handling) | `GET` · `POST` · `DELETE /api/v1/optouts` |

Field-level detail is in the `/docs` reference. Numbers on the opt-out
list are skipped by batches.

## Virtual WhatsApp chat

Every instance keeps a chat history: messages received on the linked
number and messages sent through the API (text, media and group;
status posts are not chats). History starts when the number is
linked; older chats are not imported. The dashboard chat view is built
on these endpoints, and API customers can use them too.

| Task | Endpoint |
|---|---|
| Chat list (latest first, unread count, last message) | `GET /api/v1/instances/{id}/chats?q=&limit=&offset=` |
| Messages of one chat (oldest to newest) | `GET /api/v1/instances/{id}/chats/messages?chat_jid=<jid>&limit=50&before_id=<id>&after_id=<id>` |
| Mark a chat as read (clears unread) | `POST /api/v1/instances/{id}/chats/read` with `{"chat_jid":"..."}` |
| Download a message's media file | `GET /api/v1/instances/{id}/chats/media/{messageId}` |

Chat list response:

```json
{
  "chats": [
    {
      "chat_jid": "919876543210@s.whatsapp.net",
      "phone": "919876543210",
      "name": "Customer name",
      "is_group": false,
      "unread": 2,
      "last_at": "2026-12-13T10:00:00Z",
      "last_message": { "...": "message object, see below" }
    }
  ]
}
```

Group chats are included (`is_group: true`, `phone` empty, `name` is
the group name when known). `q` searches by name and number/JID.
`limit` defaults to 50, maximum 200; use `offset` for the next page.

Message object:

```json
{
  "id": "<message-id>",
  "direction": "in",
  "chat_jid": "919876543210@s.whatsapp.net",
  "from": "919876543210@s.whatsapp.net",
  "to": "918765432109@s.whatsapp.net",
  "type": "text",
  "text": "Hello",
  "caption": "",
  "file_name": "",
  "mime_type": "",
  "has_media": false,
  "status": "received",
  "wa_message_id": "<whatsapp-message-id>",
  "created_at": "2026-12-13T10:00:00Z"
}
```

- `direction` — `in` for received, `out` for sent through the API.
- `type` — `text`, `image`, `video`, `document`, `audio`, `sticker`,
  `location`, `contact`, `reaction` or `unknown`.
- `status` — `received` for incoming; outgoing follows the queue:
  `queued`, `sending`, `sent` or `failed`.
- `has_media` — true when the media file is stored on the server and
  can be fetched from the media endpoint. Incoming media downloads in
  the background (up to 64 MB), so it can appear a moment after the
  message itself; if the download fails, the message stays without
  media.

Pagination: without cursors you get the latest `limit` messages.
`before_id` pages to older messages, `after_id` returns messages
newer than that ID (use it for polling). Giving both is rejected with
400, as is a cursor that is not a message of this chat.

Sending stays on the send endpoints above; sent messages appear in the
chat with their live status. For voice notes, upload audio as
multipart media (`type=audio`); `audio/ogg` and `audio/webm`
recordings, and `audio/mp4` files named `voice-note.m4a`, are sent as
WhatsApp voice notes (PTT). WebM/M4A recordings are converted to
Ogg/Opus on the server when ffmpeg is available.

The media endpoint returns the file bytes with the stored
`Content-Type`; documents come as an attachment download. Only your
own instance's messages are visible — another customer's instance or
message returns 404. An instance-scoped key can use the chat endpoints
of its own instance only.

## Webhooks

Each instance can have one webhook URL. On an event, WapiX POSTs a
body of the form
`{"event_id": "...", "event": "...", "instance_id": "...", "time": "...", "data": {...}}`.
Every event has its own `event_id` (also in the `X-WapiX-Event-ID`
header); retries reuse the same `event_id`, so your server can drop
duplicates by it. If a secret is set, the `X-WapiX-Signature` header
carries the HMAC-SHA256 (hex) of the whole body, so you can verify the
event really came from WapiX. Delivery is attempted 3 times in total
(immediately, then after 2s and 8s). Every attempt is recorded and
visible at `GET /api/v1/instances/{id}/webhook/deliveries`.

| Task | Endpoint |
|---|---|
| Get the webhook (URL and `has_secret`) | `GET /api/v1/instances/{id}/webhook` |
| Set or change it | `PUT /api/v1/instances/{id}/webhook` |
| Remove it | `DELETE /api/v1/instances/{id}/webhook` |
| Send a test event (`webhook.test`) | `POST /api/v1/instances/{id}/webhook/test` |
| Delivery records (`status=pending\|delivered\|failed\|dropped`, `limit`, `offset`) | `GET /api/v1/instances/{id}/webhook/deliveries` |
| Replay a failed/dropped delivery | `POST /api/v1/instances/{id}/webhook/deliveries/{delivery_id}/replay` |

Delivery records return
`{"deliveries":[{id, instance_id, instance_name, event, event_id, url, status, attempts, last_error, created_at, updated_at}], "total": N}`,
newest first. Replay resends the original payload, with the same
`event_id`, to the instance's current webhook URL (202
`{"status":"queued","event_id":...}`). Only `failed`/`dropped`
deliveries can be replayed; older records whose payload was not kept
return 409 `payload_unavailable`, and a scoped key gets 403. Replay is
blocked while the subscription is suspended or cancelled.

`PUT` body: `{"url": "https://example.com/wapix-webhook", "secret": "..."}`.
The response contains `instance_id`, `url`, `has_secret` (whether a
secret is set — the secret itself is never returned) and
`status: "set"`. **Omit the `secret` field to keep the current
secret** (the right way to change only the URL); sending
`secret: ""` removes it.

### Events

| Event | When it fires | Main `data` fields |
|---|---|---|
| `instance.pair_success` | Number linked; connection still being established | `instance_id`, `state`, `phone`, `ad_jid`, `detail` |
| `instance.connected` | Number connected and able to send | `instance_id`, `state`, `phone`, `ad_jid` |
| `instance.link_failed` | Linking failed, or the QR/pairing code expired | `instance_id`, `state`, `detail` |
| `instance.disconnected` | Connection dropped, with the reason | `instance_id`, `state`, `phone`, `ad_jid`, `detail`, `reason_code` |
| `instance.stream_replaced` | The same number connected elsewhere and replaced this connection | `instance_id`, `state`, `phone`, `ad_jid`, `detail`, `reason_code` |
| `instance.restricted` | WhatsApp restricted the number, with the expected lift time | `instance_id`, `state`, `detail`, `reason_code`, `restricted_until` |
| `instance.logged_out` | Number unlinked; it must be linked again | `instance_id`, `state`, `phone`, `ad_jid`, `detail` |
| `message.received` | Someone sent a message | see below |
| `message.sent` | A queued message went out | `message_id`, `instance_id`, `to`, `kind`, `media_type`, `wa_message_id` |
| `message.failed` | A message could not be sent, with the reason | `message_id`, `instance_id`, `to`, `kind`, `media_type`, `reason`, `attempts` |
| `webhook.test` | Test event sent from the dashboard or API | `instance_id`, `state`, `time` |

There are no delivered/read receipt events yet.

### `message.received` fields

```json
{
  "event": "message.received",
  "instance_id": "<instance-id>",
  "time": "2026-12-13T10:00:00Z",
  "data": {
    "instance_id": "<instance-id>",
    "from": "919876543210@s.whatsapp.net",
    "text": "Hello",
    "wa_message_id": "<whatsapp-message-id>",
    "type": "text",
    "caption": "",
    "chat_jid": "919876543210@s.whatsapp.net",
    "is_group": false,
    "timestamp": "2026-12-13T09:59:58Z"
  }
}
```

- `type` — `text`, `image`, `video`, `document`, `audio`, `sticker`,
  `location`, `contact`, `reaction`, and so on.
- `caption` — caption that came with media, empty if none.
- `chat_jid` — the chat the message arrived in; in a group, the sender
  (`from`) and the chat differ.
- `is_group` — whether the chat is a group.
- `push_name` — the sender's WhatsApp display name, empty if unknown.
- `timestamp` — message time (RFC3339, UTC).

## Connection health and session checkpoints

An instance response includes `last_disconnect` — `{reason_code,
detail, at}` for the most recent disconnect, or `null` if it has never
disconnected. If WhatsApp has restricted the number,
`restricted_until` says when the restriction is expected to lift. The
server probes every connected instance about once a minute; a session
that stops answering is marked disconnected (with the reason recorded
and a webhook sent) and reconnected, and disconnected instances also
retry on their own with backoff — except ones disconnected by hand.

A session checkpoint lets you move a linked number to another server
without linking again:

| Task | Endpoint |
|---|---|
| Export a checkpoint file (sealed with a passphrase) | `POST /api/v1/instances/{id}/checkpoint/export` |
| Import a checkpoint file | `POST /api/v1/instances/{id}/checkpoint/import` |

```bash
# Export: the response has a filename and the sealed file as base64
curl -X POST $BASE/api/v1/instances/<id>/checkpoint/export \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"passphrase": "at-least-12-characters"}'

# Import into an instance that is not connected
curl -X POST $BASE/api/v1/instances/<id>/checkpoint/import \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"passphrase": "at-least-12-characters", "data": "<data from the export>"}'
```

The passphrase needs at least 12 characters. The file is sealed with
PBKDF2 and AES-256-GCM — **if you forget the passphrase the file is
useless; there is no recovery.** Checkpoints need an account-level key
or session; an instance-scoped key gets 403. After import the instance
is `disconnected` and reconnects on its own.

## Ban risk

**This gateway does not run on WhatsApp's official Business
Platform; numbers link as companion devices, and WhatsApp can
restrict or ban a number at any time** — especially when recipients
block or report it. Only message people who have agreed to hear from
you.
