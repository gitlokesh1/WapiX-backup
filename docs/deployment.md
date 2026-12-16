# Deploying WapiX

WapiX ships as one Docker image containing the gateway, the dashboard
and the landing page. It needs PostgreSQL alongside it.
`docker-compose.yml` in the repository root starts both.

## Requirements

- A Linux server with Docker and Docker Compose
- At least 1 GB of RAM; give it more if you link many numbers
- Optional: a domain, with a reverse proxy (Caddy or Nginx) in front
  for HTTPS

## Steps

1. Clone the repository and enter it.

2. Create the settings file and fill it in:

   ```bash
   cp .env.example .env
   ```

   Set `POSTGRES_PASSWORD` to a strong password, and fill in the
   operator values that `.env.example` marks as required. Every
   setting is explained in that file. Never commit `.env`.

3. Start it:

   ```bash
   docker compose up -d --build
   ```

   The first build takes a few minutes. Database migrations run
   automatically once PostgreSQL is ready.

4. Check that it is up:

   - Health: `curl http://<server>:8080/health` returns
     `{"status":"ok",...}`
   - Landing page: `http://<server>:8080/`
   - Dashboard: `http://<server>:8080/dashboard`
   - API reference: `http://<server>:8080/docs`

5. Record the bootstrap customer ID. On first start the server log
   prints it:

   ```bash
   docker compose logs wapix | grep WAPIX_DEFAULT_CUSTOMER_ID
   ```

   Put that value in `.env` as `WAPIX_DEFAULT_CUSTOMER_ID=` and run
   `docker compose up -d` again, so the same customer (and its linked
   sessions) is used after restarts instead of a new one being
   created.

## HTTPS

WapiX itself serves plain HTTP. Put a reverse proxy in front of it for
a domain; Caddy, for example, obtains certificates on its own:

```
wapix.example.com {
    reverse_proxy localhost:8080
}
```

Always send API keys over HTTPS, never plain HTTP, once the server is
reachable from the internet. If the proxy is one you trust to set
`X-Forwarded-For` correctly, also set `WAPIX_TRUST_PROXY=1` so rate
limiting sees the real client address; do not set it on a server that
is directly exposed, or clients could spoof that header.

## Day-to-day commands

| Task | Command |
|---|---|
| Follow the logs | `docker compose logs -f wapix` |
| Stop | `docker compose down` |
| Update to a new version | `git pull && docker compose up -d --build` |
| Back up the database | `docker compose exec db pg_dump -U wapix wapix > backup.sql` |

Data lives in two Docker volumes: `wapix-db` (PostgreSQL — customers,
instances, sessions, queue) and `wapix-data` (uploaded media).
**Back up the database regularly.** The linked sessions live there; if
that volume is lost, every number has to be linked again.

## Configuration

Settings are environment variables, normally set through `.env`. The
operator settings are documented in `.env.example`; the rest are:

| Setting | Meaning | Default |
|---|---|---|
| `DATABASE_URL` | PostgreSQL connection string (compose builds it for you) | — |
| `WAPIX_DEFAULT_CUSTOMER_ID` | Bootstrap customer ID from step 5 | created on first start |
| `WAPIX_SEND_INTERVAL_MS` | Minimum gap between two messages from one instance | `3000` |
| `WAPIX_HEALTH_INTERVAL_SEC` | How often connected instances are probed; `0` turns the monitor off | `60` |
| `WAPIX_TRUST_PROXY` | `1` to trust `X-Forwarded-For` from a reverse proxy | off |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | Enables "Continue with Google" on the login page; leave unset to hide the button | — |
| `WAPIX_PORT` | Port published by compose | `8080` |
| `PORT` | Port assigned by the hosting platform (for example Render); takes precedence over `WAPIX_ADDR` | — |
| `WAPIX_ADDR` | Address the server listens on | `:8080` |
| `WAPIX_WEB_DIR` / `WAPIX_LANDING_DIR` / `WAPIX_MEDIA_DIR` | Dashboard, landing page and media folders | set in the image |

## Ban risk

**This gateway does not run on WhatsApp's official Business
Platform; numbers link as companion devices, and WhatsApp can
restrict or ban a number at any time.** Only send to people who have
agreed to receive messages. See the README for the full statement.
