# WapiX

WapiX is a WhatsApp gateway. A customer links a WhatsApp number by QR
code or pairing code — the number connects as a companion device, the
same way WhatsApp Web does — and then sends and receives messages from
their own software (billing, CRM, a shop's order system, a notification
service) through a REST API and webhooks. A web dashboard covers
instances, API keys, chats, message logs and usage.

It runs as one Go program with a PostgreSQL database. The same build
serves the hosted service and the Docker image for self-hosting.

## What it does

- Link numbers by QR code or pairing code; each number is an
  *instance* with a stable slot, so re-linking after a logout keeps the
  same API keys, webhooks and settings.
- Send text, media (photo, video, document, audio), group messages and
  status posts through a rate-controlled queue, with a message log,
  usage counts, and cancel/retry per message. Sends accept an
  `Idempotency-Key` so a retry does not send twice.
- Receive replies and status changes as signed webhooks (HMAC-SHA256),
  each event with its own ID; failed deliveries can be replayed.
- Virtual WhatsApp in the dashboard: read and reply to chats of a
  linked number without picking up the phone. Chat history starts at
  link time; older history is not imported.
- Groups (create, members, invite links) and number checks (is this
  number on WhatsApp, up to 100 at a time).
- Special Features batches for bulk sending: message rotation, typing
  simulation, delays, batch rests, quiet hours, limits and reports.
- Connection health is monitored. If WhatsApp restricts a number or
  the connection drops, the dashboard and webhooks show the reason and,
  for restrictions, when it is expected to lift. Disconnected instances
  reconnect on their own with backoff.
- Session checkpoint export/import: move a linked number to another
  server with a passphrase-protected file instead of linking again.
- API keys can be scoped to a single instance. Errors and the
  dashboard are available in English, हिन्दी and 中文.

The WhatsApp protocol layer is our fork of
[whatsmeow](https://github.com/tulir/whatsmeow), vendored in
`third_party/whatsmeow`. It carries three session-safety fixes that
upstream does not have: a spurious 401 right after reconnect does not
erase the session, a 403 lock/checkpoint does not delete the session
store, and broken app-state patches are skipped instead of cutting the
whole link. See [third_party/README.md](third_party/README.md).

## Plans

Plans differ only in how many numbers can be linked: Starter 1,
Growth 5, Business 20, with custom limits above that. Pricing is not
set yet and there is no payment gateway integration; subscriptions are
arranged directly for now. When a subscription ends without renewal
there is a 7-day grace period (sending continues, new instances cannot
be created), after which sending stops until renewal.

## Running it

With Docker (gateway, dashboard, landing page and PostgreSQL):

```bash
cp .env.example .env   # fill in the required values
docker compose up -d --build
```

Then open `http://localhost:8080/` (landing page) or
`http://localhost:8080/dashboard`. `curl http://localhost:8080/health`
should return `{"status":"ok",...}`.

Full steps, HTTPS setup, backups and the configuration reference are in
[docs/deployment.md](docs/deployment.md). Every setting is listed with
comments in [.env.example](.env.example).

## API

The customer API is documented on the running server at `/docs`, with
the OpenAPI spec at `/api/v1/openapi.json`. A written reference is in
[docs/api.md](docs/api.md), and the design is described in
[docs/architecture.md](docs/architecture.md).

## Layout

| Path | What is in it |
|---|---|
| `cmd/server` | Program entry point |
| `internal/engine` | WhatsApp protocol layer (whatsmeow fork) |
| `internal/session` | Instance lifecycle, health checks, reconnects |
| `internal/queue` | Outgoing message queue and rate control |
| `internal/webhook` | Webhook delivery, signing, retries, replay |
| `internal/api` | REST API, auth, OpenAPI spec |
| `internal/store` | PostgreSQL storage and migrations |
| `internal/billing` | Plans and subscription state |
| `internal/batch` | Special Features bulk sending |
| `web/` | Dashboard (React) |
| `landing/` | Public landing page and legal pages |
| `third_party/whatsmeow` | Vendored whatsmeow fork |

## Development

You need Go 1.26, Node 20 and a PostgreSQL database.

```bash
# dashboard
cd web && npm ci && npm run build && cd ..

# server (reads its settings from the environment; see .env.example)
go run ./cmd/server

# tests
go test ./...
```

Tests that need a real database run only when
`WAPIX_TEST_DATABASE_URL` is set.

## Ban risk

**WapiX does not run on WhatsApp's official Business Platform.** It
links a number as a companion device. WhatsApp's terms prohibit bulk
and automated messaging, and WhatsApp warns that linking an account to
an unofficial app may lead to a temporary or permanent ban. **WhatsApp
can restrict or ban any number at any time, and that is outside our
control.** The session-safety work above protects against technical
glitches, and restrictions are reported with their reason — but no
one can promise a ban will never happen. Only message people who have
agreed to hear from you.
