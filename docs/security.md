# Security

What protects the site, its server and its visitors. To report a vulnerability, see
[SECURITY.md](../SECURITY.md).

- **Strict content security policy.** The page loads scripts, styles, fonts and images only from
  its own origin, plus the script of Cloudflare Web Analytics (cookieless page-view counts). This
  blocks injected scripts and any other third-party code.
- **Escaped output.** Menu texts come from other websites and are always HTML-escaped by Go's
  templates, so a dish name can't inject markup.
- **No cookies, no settings on the server.** The page is the same for everyone; the language and
  all other settings are applied in the browser. There is nothing for the server to parse or
  store per visitor, and request headers are capped at 32 KB.
- **Anonymous statistics only** (with `STATS=on`). `POST /api/stats` takes a report of at most
  1 KB with a fixed set of fields and values (anything else is refused), only from the site's
  own pages, and at most 2 a second overall. Each field, and the 10 minutes the report arrived
  in, is added to the day's totals on its own, never in combination; nothing else about the
  request is kept. Totals are kept for 90 days.
- **No open photo proxy.** `/photos/` serves only photos of dishes on the menus, looked up by a
  hash. Anyone else's URLs, and paths that try to leave the cache folder, get a 404. Photos are
  downloaded only from ETH's and FOOD2050's image addresses, redirects included, so a broken
  or hostile source can't make the server call other addresses. A failed download is retried
  after 5 minutes at the earliest.
- **Size limits on photos.** A source's image may be at most 15 MB and 25 megapixels, and no side
  more than four times as long as the other. Its size is checked before decoding, so one
  oversized image can't exhaust the memory. At most four photos are downloaded at a time, each
  only once, and resizing at the same time may use at most the memory of three of the largest
  photos (counting the resizer's buffers), so photos arriving
  together can't either. An image that makes a decoder crash fails only that photo.
- **Admin page behind two locks.** Cloudflare
  Access asks for the login, and the server checks Access's signed token itself (RS256,
  audience, issuer and expiry, against the team's published keys), so a request that gets
  around Cloudflare is still refused. Without Access configured, the page doesn't exist. It is
  never cached and asks search engines not to index it.
- **Limited admin buttons.** All that `/admin` can fetch is menus and failed photos, only
  from the known sources. The buttons need the same login and work only from the page itself, so
  another website can't press them. One refresh runs at a time, and after everything was fetched
  three times in a row, the next is possible about every 3 minutes, so even a stolen login can't
  flood the sources. The only other button marks warnings and errors as seen. Requests without a
  login are logged at most once a minute.
- **No accounts, no personal data.** Nothing on the server can be changed from outside:
  refreshes run on the timer, when started on the admin page, or once when a photo on the menus
  turns out to be deleted at its source. Responses from the sources are size-limited. The logs leave
  out visitors' addresses and all request headers, so nothing personal is stored. The same goes
  for the saved warnings and errors (`data/logs/`) and for `data/monitor.json`:
  requests are counted by kind of route, status and duration only.
- **Locked-down containers.** The image holds only the program (distroless, about 20 MB). Both
  containers run as unprivileged users on a read-only filesystem with a memory limit, without
  Linux capabilities (Caddy keeps only the one to listen on ports 80 and 443), and can't gain
  privileges.
- **Pinned dependencies.** Images are pinned by digest and CI actions by commit, so a changed
  upstream release can't slip in unnoticed.
- **Absolute links from configuration.** Link previews use `DOMAIN`, not the request's `Host`
  header.
- **HTTPS only.** Caddy redirects HTTP to HTTPS and sends HSTS, so browsers keep using HTTPS.
- **Real addresses only from the proxy.** Caddy trusts the visitor address in a PROXY header only
  from the proxy's fixed address (`172.31.250.2`), so another container can't fake one.
- **Timeouts.** The server limits how long reading and writing a request may take. This stops
  slow clients from holding connections open.

Keep the server and the images up to date. ETH's API is called with the client id that ethz.ch
itself uses. FOOD2050 is read from its website, so if the site changes, UZH menus stop updating
while the tests still pass. Watch the logs for `FOOD2050 refresh failed` and `FOOD2050 canteen
has no dishes`, or `/healthz` for `stale` and `empty`.
