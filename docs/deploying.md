# Deploying

Everything runs in Docker on one server, behind the shared
[webserver-proxy](https://github.com/gmiszori/webserver-proxy). The proxy owns ports 80 and 443
and passes this domain's traffic to Caddy without decrypting it. Caddy gets and renews the HTTPS
certificate by itself and passes requests on to Mensaplan Zürich. Neither is reachable from outside
except through the proxy.

1. Point the domain's DNS A (and AAAA) record at the server.
2. Open inbound TCP 80 and 443, and make sure the proxy is running with `MENSA_DOMAIN` set to
   your domain.
3. On the server:
   ```bash
   git clone https://github.com/gmiszori/mensaplan-zurich && cd mensaplan-zurich
   cp .env.example .env   # set DOMAIN
   docker compose run --rm --no-deps --user root --cap-add CHOWN --cap-add DAC_READ_SEARCH --entrypoint chown caddy -R 10003:10003 /data /config
   docker compose up --build -d
   ```
   The second command runs once: Caddy runs as user 10003 and needs its certificate volumes to
   belong to it. Servers set up before this change need it once too.

To update, pull the new code and run `docker compose up --build -d` again. Menus and photos live
in the `data` volume and certificates in `caddy_data`, so restarts and updates lose nothing.
All images are pinned by digest: Caddy in `docker-compose.yml`, Go and the runtime image in the
`Dockerfile`. To update one, change its tag and digest there
(`docker buildx imagetools inspect <image>` shows the digest).

## Versions

The running version is in the file `VERSION` (e.g. `1.0.0`). `/healthz` and the start-up log
show it. To release, raise it in a pull request. Once that is merged, update your `main`, tag its
commit with the same number and push the tag (only the repository's owner can push `v*` tags):

```bash
git tag v1.0.0
```

```bash
git push origin v1.0.0
```

The Release workflow then creates the GitHub Release, listing the commits since the previous
tag. It fails if the tag and `VERSION` differ.

Deploys keep what visitors and the server saved, so new code must read what old code wrote.
Visitors' settings carry a format version (`v` in localStorage), and `app.js` converts older
settings step by step (`MIGRATIONS`) instead of resetting them. `data/menus.json` does the same
with its `version` field and the `migrations` in `internal/menu/store.go`. Both keep data from
newer code as it is, so rolling back is safe too.

Behind Cloudflare, the page can be answered from Cloudflare's copy, up to a minute old (it
sends `CDN-Cache-Control: max-age=60`). Cloudflare only keeps HTML pages when a Cache Rule says
so: for requests with URI path equal to `/`, set *Eligible for cache*, Edge TTL *Use cache-control
header if present*, and Browser TTL *Respect origin*, so browsers keep asking again.

Logs: `docker compose logs -f`. Caddy writes one line per request, without the visitor's
address or any request header. Docker keeps at most 30 MB of logs per container, and deletes them
when an update replaces the container. The warnings and errors of Mensaplan Zürich itself are
therefore also saved in the `data` volume for 30 days, in a file per day (`logs/2026-12-17.jsonl`,
one JSON object per line). To copy them out:

```bash
docker compose cp mensaplan:/data/logs ./logs
```

To try the production setup locally, start the proxy first with `PUBLIC_BIND_IP=127.0.0.1` and
`MENSA_DOMAIN=localhost` in its `.env`. Without a `.env` here, Caddy then serves https://localhost
with a local certificate.

## Configuration (`.env`)

| Variable | Default | |
|----------|---------|--|
| `DOMAIN` | `localhost` | The domain Caddy serves and gets the certificate for. Must match `MENSA_DOMAIN` in the proxy. |
| `ORIGIN_PULL` | `off` | `on`: accept only connections that present the client certificate Cloudflare sends for this zone (Authenticated Origin Pulls). Turn it on only after it is enabled in Cloudflare. |
| `STATS` | `off` | `on`: the page sends its anonymous daily usage report, and the settings offer to turn it off. Turn it on once the privacy policy describes it. |
| `CF_ACCESS_TEAM`, `CF_ACCESS_AUD` | (none) | The Cloudflare Access team and the AUD tag of the application guarding `/admin`. Without both, there is no admin page. |

## Admin page

`/admin` sits behind [Cloudflare Access](https://developers.cloudflare.com/cloudflare-one/applications/configure-apps/self-hosted-apps/)
(free for up to 50 users). Cloudflare asks for the login. The server also checks the token
Cloudflare adds to each request it lets through, so `/admin` stays closed to anything that
reaches the server another way.

1. In Cloudflare Zero Trust, add a *self-hosted* application for `<DOMAIN>/admin` (the path
   covers `/admin/...` too). Give it a policy that allows only your email address, logging in
   by one-time code or GitHub.
2. Copy the application's *Application Audience (AUD) tag*, and your team name (Zero Trust →
   Settings → Custom pages: `<team>.cloudflareaccess.com`).
3. Set `CF_ACCESS_TEAM` and `CF_ACCESS_AUD` in `.env` and run `docker compose up -d`. The log
   says `admin page on, behind Cloudflare Access`.
4. Check: `curl -i https://<DOMAIN>/admin` is redirected to the Cloudflare login, and the page
   opens in a browser after logging in.

For local development, `ADMIN_DEV=1 go run .` serves `/admin` without a login. That works only
while `DOMAIN` is unset or `localhost`.
