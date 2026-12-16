# WapiX architecture

WapiX links a customer's WhatsApp number as a companion device (QR
code or pairing code, like WhatsApp Web) and exposes it through a REST
API, signed webhooks and a web dashboard. It is one Go program backed
by PostgreSQL; the same build runs the hosted service and the Docker
image used for self-hosting.

This document describes how the system is put together and why. The
customer API itself is in [api.md](api.md); running the server is in
[deployment.md](deployment.md).

## Components

```
Customer software ──REST API──┐
                              ├──► API layer ──► Queue ──► Session manager ──► Engine ──► WhatsApp
Customer browser ──dashboard──┘        │              │              │
                                       └────── PostgreSQL ──────────┘
Webhooks ◄── events (replies, delivery, disconnects, restrictions)
```

- **Engine** (`internal/engine`) is the only part that speaks the
  WhatsApp protocol. It wraps our fork of whatsmeow, vendored in
  `third_party/whatsmeow`. Everything above it works in terms of
  instances and messages, not protocol details.
- **Session manager** (`internal/session`) owns each instance's
  lifecycle: linking, readiness checks, health probes, reconnects and
  the restart sequence.
- **Queue** (`internal/queue`) sits between the API and the engine.
  Messages never go to the engine directly; they are stored, sent in
  order per instance with a minimum gap between them, and their status
  is recorded.
- **API layer** (`internal/api`) serves the REST API, the dashboard,
  the landing page and the API reference from the same process.
- **Store** (`internal/store`) is PostgreSQL for everything: customers,
  instances, API key hashes, the queue, webhook deliveries, chat
  history, disconnect records and the whatsmeow session store.
  Migrations run at startup.
- **Billing** (`internal/billing`) holds plans and subscription state;
  **batch** (`internal/batch`) implements the Special Features bulk
  sending on top of the same queue.

## Instances and identity

Each linked number is an **instance** with a stable slot ID that never
changes. The slot belongs to the customer account, not to the phone
number: if a number is unlinked and linked again, it goes back into
the same slot and keeps its API keys, webhook and settings.

On the WhatsApp side, identity is the full AD JID (number plus device
number), never the number alone, because one number can have several
companion devices. One slot holds one session at a time, and one
session is never shared between slots.

Records whose owner is unclear are never deleted automatically.
Reconciliation at boot repairs what it can prove and leaves the rest
alone; deleting a session happens only on a confirmed logout, an
explicit customer action, or instance deletion.

### Lifecycle

- **Created** — the customer makes an instance; the plan's instance
  limit is checked here.
- **Link pending** — a QR code or pairing code is showing. If nobody
  links in time, the attempt expires instead of leaving a half-open
  session.
- **Connected** — linked *and* verified: a bounded readiness probe
  must get an answer from the session before the instance is reported
  connected, because "linked" and "able to send" are not the same
  thing.
- **Disconnected** — the connection dropped. The reason is recorded,
  a webhook fires, and the session manager reconnects with jittered
  backoff. Queued messages wait rather than burning retries while the
  number is offline.
- **Restricted** — WhatsApp has applied a restriction. This is not a
  logout: the session is kept, and the reason and expected lift time
  are shown in the dashboard and sent by webhook.
- **Logged out** — the device was removed (from the phone, or the
  number was re-registered). The slot and its history stay; the
  customer links again into the same slot.

## Session safety

A companion session is a cryptographic identity, not a login. Most
"random logouts" in gateways of this kind are the library deleting
that identity after a transient error. The fork therefore carries
three fixes upstream whatsmeow does not have (details in
`third_party/README.md`):

1. A spurious 401 arriving shortly after reconnect does not erase the
   session; the connection is allowed to recover.
2. A 403 lock/checkpoint does not delete the session store; the
   session survives until the lock clears.
3. Broken app-state patches are skipped
   (`SkipBrokenAppStatePatches`) instead of tearing down the link.

Sessions live in PostgreSQL through whatsmeow's SQL store, so they are
transactional and backed up with everything else — there is no session
folder to corrupt. For moving a number between servers, a checkpoint
export seals the session into a passphrase-protected file (PBKDF2 +
AES-256-GCM) that can be imported into an empty instance elsewhere.

### Restarts and health

After a restart or deploy, sessions do not all reconnect at once. The
session manager collects the previously connected instances, shuffles
the order, connects them spaced out, and runs a retry sweep for the
ones that did not come up. Reconnect backoff has jitter (a floor of
about 2 seconds, up to +100% randomness, capped at 90 seconds) so
sessions do not retry in lockstep.

A health monitor probes every connected instance about once a minute
(configurable, can be turned off). A session that stops answering —
"connected" on paper, dead in practice — is marked disconnected with
the reason recorded, a webhook is sent, and reconnection is
attempted. The dashboard never shows a healthy state the server has
not verified.

### Disconnect reasons

Every disconnect is stored with its time, reason code and a plain
explanation, and the latest one is part of the instance response.
Restriction, technical drop and ban are reported as different states
with different next steps, because the fix for each is different.

## Queue and sending

Every outgoing message is a database row before it is a network call,
so a restart loses nothing. Each instance has its own queue; one
instance being restricted or offline does not block others. Sending
is rate-controlled per instance (default minimum gap 3 seconds,
configurable), and per-customer request/message limits apply at the
API layer.

Send endpoints accept an `Idempotency-Key`; repeating a key on the
same instance returns the original message instead of sending again.
Message status (`queued`, `sending`, `sent`, `failed`, `cancelled`)
and the failure reason stay queryable through the API and the
dashboard's Messages page, where a message can be cancelled or
retried.

Bulk batches (Special Features) are built on the same queue: rotation
of message variants, typing simulation, random delays, batch rests,
quiet hours, per-hour/day limits, opt-out handling and reports all
decide *when* a message enters the queue; the queue still decides how
it goes out.

## Webhooks

Events — link success, connected, disconnected with reason,
restricted with lift time, logged out, message received/sent/failed —
are POSTed to the instance's webhook URL. Each event has a stable
`event_id` that retries reuse, so receivers can deduplicate. When a
secret is set, the body is signed with HMAC-SHA256 in the
`X-WapiX-Signature` header. Delivery is attempted three times
(immediately, +2s, +8s); every attempt is recorded, and a failed
delivery can be replayed from the dashboard or API. There are no
delivered/read receipt events yet.

## Accounts, plans, tenancy

Customers sign up with email and password (bcrypt-hashed; sessions are
stored as token hashes) or use an API key. Keys can be scoped to a
single instance and are stored only as hashes; the full key is shown
once at creation. Every request is checked against the owning
account — one customer cannot see or touch another's instances, keys,
messages or chats, and asking for someone else's resource returns
404, not a hint that it exists.

Plans differ only in instance limit: Starter 1, Growth 5, Business
20, with custom limits above that. Subscriptions move through
`active`, a 7-day `grace` period after the end date (sending
continues, new instances blocked), and `suspended`/`cancelled`
(sending and most writes blocked with a reason; reading, login and
deletion still work). Pricing is not set and there is no payment
gateway integration yet; plan changes are made by the operator.

## Deployment and scale

One process, one database, one Docker image (gateway, dashboard and
landing page together). The hosted service and a self-hosted install
run the same image, so behaviour does not differ between them.
Updates are a new image and a restart; sessions reconnect through the
spaced sequence above and customers do not link again.

The protocol client is light compared with browser-based gateways —
hundreds of sessions in one process is realistic — so the practical
limits are reconnect load, aggregate message rate and database load,
not RAM per session. There is no worker sharding today: if instance
counts outgrow one server, instances would be assigned to worker
processes with a per-session lock so a number never runs in two
places. That is a known future step, not built.

## Risks, stated plainly

**WapiX does not run on WhatsApp's official Business Platform.**
Numbers link as companion devices. WhatsApp's terms prohibit bulk and
automated messaging, and WhatsApp warns that linking to an unofficial
app may lead to a temporary or permanent ban. **WhatsApp can restrict
or ban any number at any time, and that is outside our control.**
What the engineering above does is narrower: sessions do not die from
technical glitches, restrictions are reported with their reason and
expected end, and re-linking is one QR scan. It cannot and does not
promise that a ban will never happen.

Recipient behaviour is what enforcement reacts to — blocks and reports
above all. Rate control, opt-out handling and the acceptable-use
rules exist for that reason: message only people who agreed to hear
from you, and respect blocks and opt-outs.

The durable alternative is the official WhatsApp Business Platform
(opt-in, approved templates, quality ratings). Because the engine is
isolated behind the session manager, an official-API engine could be
added later without changing the customer API or dashboard. It is not
built today, and customers who need the official platform now should
use a Meta Business Solution Provider.
