# Mensaplan Zürich

Mensaplan Zürich shows the menus of the ETH, UZH and other canteens in the city (and ETH Basel)
on one page, with prices, photos and allergens. It started as *UniEats* at VISCon Hackathon 2026
(team VISard Lizards). It was then rewritten from scratch as one small Go program with no
database and no accounts. The code was written with AI under my direction.

![Opening a dish, starring a canteen so it moves to the top, then picking another day in the calendar](docs/images/demo.gif)

[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/server-Go-00ADD8)
![Docker](https://img.shields.io/badge/runs%20in-Docker-2496ED)

## Why Mensaplan Zürich

The most complete and the fastest way to see what's for lunch in Zürich, on any phone, with no
app to install.

| | **This** | Official sites<br>([ETH](https://ethz.ch/de/campus/erleben/gastronomie-und-einkaufen/gastronomie/menueplaene.html), [UZH](https://www.mensa.uzh.ch/)) | [ETH Mensa](https://apps.apple.com/app/id1613899399) | [MensaZH](https://github.com/fflopsi/mensa-zh) | [Zmittag](https://lukasaxelsen.github.io/eth-uzh-zmittag/) | [Ask Claude](https://claude.ai) |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| ETH and UZH together | ✅ | ❌ | ✅ | ✅ | ✅ | ✅² |
| Favourite canteens on top | ✅ | ❌ | ❌¹ | ✅ | ❌ | ✅² |
| Starred dishes, marked on any day | ✅ | ❌ | ❌ | ❌ | ❌ | ✅² |
| Vegetarian or vegan only | ✅ | ✅³ | ❌ | ✅ | ❌ | ✅² |
| Hide your allergens | ✅ | ✅⁴ | ✅ | ❌ | ❌ | ✅² |
| Nutrition values | ✅ | ✅ | ❌ | ✅ | ✅ | ✅² |
| Budget limit for your price group | ✅ | ❌ | ❌ | ❌ | ❌ | ✅² |
| Nearest canteen first | ✅ | ❌ | ❌ | ❌ | ❌ | ✅² |
| Works offline | ✅⁵ | ❌ | ✅ | ✅ | ❌ | ❌ |
| Exact menus, straight from the source | ✅ | ✅ | ✅ | ✅ | ✅ | ❌⁶ |
| No install, any phone | ✅ | ✅ | ❌ | ❌ | ✅ | ❌⁷ |

¹ It moves the canteens you open most to the top on its own.\
² Only if you ask for it.\
³ Only on UZH's menu pages, one canteen at a time.\
⁴ Only on UZH's menu pages, one canteen at a time, and only gluten and lactose.\
⁵ Every day it offers (up to ten) is saved, photos included.\
⁶ A language model can skip or misread a dish.\
⁷ It needs a Claude account.

Compared in December 2026.

[![Open mensa.miszori.dev](https://img.shields.io/badge/open-mensa.miszori.dev-19c37d?style=for-the-badge)](https://mensa.miszori.dev)

## Features

- **Every menu on one page.** 34 canteens from ETH Zurich and the ZFV (UZH and others), with
  real prices for students, staff and external guests. Each dish shows its diet as an icon and
  the counter it is served at.
- **Dish details.** Tap a dish to see its photo large, its ingredients and allergens. Only one
  dish is open at a time, centred on the screen. The Expanded dishes setting opens all of them
  instead.
- **Nutrition values.** An opened dish shows its kcal, carbohydrates, fat and protein per 100 g,
  and the portion's weight where the canteen publishes it. "All values" adds saturates, sugars,
  fibre and salt.
- **Your campuses, your diet.** Settings show only the campuses you pick, only vegetarian or
  vegan dishes, and hide dishes with the allergens you choose. Changes apply immediately.
- **Your budget.** A slider hides dishes that cost more than you want to pay, for your price
  group; tick a box to see them below the others instead, under "Over budget".
- **Nearest first.** Sort the canteens by distance, with the distance shown on each one;
  favourites stay on top, the nearest of them first. The browser asks for your location on
  each visit; it is never stored or sent.
- **Favourites and starred dishes.** A starred canteen stays at the top of the page. A starred
  dish is listed first and marked wherever it is on the menu, on any day.
- **Any day, lunch or dinner.** The calendar button in the bottom right corner shows menus up to
  two weeks ahead. After 15:00 it switches to dinner on its own. A search bar can be turned on in
  the settings.
- **No account, no cookies.** Settings stay in your browser (localStorage) and never reach the
  server. With statistics on (`STATS=on`), the page sends one anonymous report a day saying which
  features are on and roughly how many canteens and dishes are starred (never what is chosen,
  such as which allergens or dishes), without any ID. A
  setting turns it off, and it is never sent when the browser asks sites not to track.
- **German and English, light and dark.** The language follows the browser until you pick one.

## Quick start

You need Go 1.27 or newer.

```bash
go run .
```

Open http://localhost:8080. The first start fetches all menus, which takes about a minute.
UZH prices take a few minutes the very first time and are cached after that. Menus are saved in
`./data`, so later starts show the last known menus right away.

The program reads three optional environment variables: `ADDR` (default `:8080`), `DATA_DIR`
(default `./data`) and `DOMAIN`, the public domain used for absolute links in link previews
(default: the address of each request).

Run the tests with:

```bash
go test ./...
```

The browser tests check the page's JavaScript (switching days, the offline copies, the layout)
in headless Chrome and in WebKit, Safari's engine, against a test site with made-up menus
(`test/browser/site`). They need Node.js, Chrome or another Chromium browser, and Playwright's
WebKit build:

```bash
cd test/browser
npm ci
npm run install-webkit   # once (on Linux, add --with-deps for the libraries it needs)
npm test   # CHROME_PATH=/path/to/chrome npm test, if Chrome isn't at /usr/bin/google-chrome
```

`BROWSERS=chromium npm test` or `BROWSERS=webkit npm test` runs them in one browser only.

## How it works

```
                                          hourly and when canteens open
Browser ─► proxy ─► Caddy (HTTPS) ─► Mensaplan Zürich ◄──────────── ETH menu API
                                     (Go, one binary) ◄──────────── app.food2050.ch (UZH and other ZFV canteens)
                                            │
                                            └─ data/menus.json, data/photos/, data/monitor.json
```

1. **Fetching.** On start, on every full hour and whenever a canteen opens for lunch or dinner,
   the program asks both sources for the current week and the two following ones. ETH has a
   JSON API. FOOD2050 has no API, so the program reads the data its pages embed for the
   browser. If a source is down, the menus it delivered earlier stay.
2. **Storing.** Menus live in memory and are saved to `data/menus.json` after every refresh. A
   few weeks of menus for ~35 canteens is well under a megabyte, so there is no database. If the
   file can't be read at start (cut short by a power cut, say), it is moved aside as
   `menus.json.broken-<time>` and the next refresh fills the store again.
3. **Showing.** Every page request renders the HTML from the stored menus, the same for every
   visitor, with every text in English and German. In the browser, `boot.js` sets the
   language (the saved one, else the browser's) and theme before anything is drawn. `app.js` then applies the other settings
   (prices, filters, favourites, starred dishes) while placeholder cards show, filters
   instantly as you type or change settings, and animates opening dishes.
4. **Photos.** The first request for a photo downloads the original once. It saves a 168 px
   thumbnail and an 828 px wide version in `data/photos/`. Photos of dishes that are no longer
   on any menu are deleted after each refresh.

| Directory | What |
|-----------|------|
| `main.go` | Starts everything: the refresher in the background and the web server. |
| `internal/catalog/` | The list of canteens (`canteens.json`): name, campus, address and where each menu comes from. **Add or fix a canteen here.** |
| `internal/menu/` | The data model (day, meal, dish), the store that saves `data/menus.json`, and clean-up of allergen names and ALL-CAPS names. |
| `internal/eth/` | Reads ETH's weekly menu plans in English and German. |
| `internal/food2050/` | Reads FOOD2050 weekly pages and dish pages (prices, photo, nutrition values) by decoding the Next.js data in them. |
| `internal/refresh/` | Runs both sources on a timer and writes into the store. |
| `internal/photos/` | Downloads, resizes and caches dish photos. It serves only photos of dishes on the menus. |
| `internal/monitor/` | Counts requests (by kind of route, status and duration), memory and CPU per minute for 7 days, and daily totals for 90 days, saved in `data/monitor.json`. Keeps the latest warnings and errors in memory. Nothing about visitors. |
| `internal/stats/` | Receives the anonymous usage reports (`POST /api/stats`) and checks them against the fixed list of fields. |
| `internal/admin/` | The admin page (`/admin`): the check of the Cloudflare Access token, the page in the site's design, its buttons that fetch menus and photos again (`manage.go`), and its charts (`admin.js`, from `/admin/data.json`), which zoom and scroll. |
| `internal/web/` | The web server: routes, all texts in English and German, the page template, and `static/` (CSS, JavaScript, fonts). |
| `test/browser/` | Browser tests of `app.js` and `sw.js` in Chrome and WebKit, with Playwright, and the test site they run against. |
| `docs/` | The demo GIF; `og-image.html`, the source of the image shown when a link to the site is shared; and `launch-image.html`, the source of the images an iPhone shows while the app added to the home screen starts (`npm run launch-images` in `test/browser`). |

Routes: `/` is the page (`?day=YYYY-MM-DD&meal=lunch|dinner`).
`/photos/<key>.jpg` and `/photos/<key>-large3.jpg` serve photos. `/api/days` lists a short hash
of each offered day's page, which changes whenever its menus (or photos) do; the offline copies
use it to see with one small request which saved days are current. `/healthz` answers while the
server runs (Docker's health check uses it), shows the running version and lists sources that haven't refreshed for 6 hours
as `stale`. It also lists FOOD2050 menu pages that have loaded without any dishes in three
refreshes in a row as `empty` (`canteen/meal`, e.g. `uzh-obere-mensa/lunch`): such a menu has
most likely moved to a new address. Waiting for three refreshes (one to three hours) skips the
few minutes in which FOOD2050 sometimes answers with empty weeks. It is public, so an outside uptime monitor can watch it too, and alert
when it doesn't contain `"stale": []` (or `"empty": []`).

`/admin` is the operator's page, behind a login (see [Admin page](#admin-page)): the server's
load (requests, server errors, page time, memory and CPU over 24 hours or 7 days), the refreshes
of the last 7 days with every menu page's result, photos whose download fails and why, totals per day for
90 days, the anonymous usage statistics (with the browsers of yesterday, of this week and on average per weekday), and the latest warnings and errors. The page updates itself every minute. Under *Manage*, buttons fetch the menus of one canteen,
all that failed or everything again at once, and photos whose download failed (one refresh at
a time, and only so many in a row). With `STATS=on`,
`POST /api/stats` receives the page's daily usage report.

## Deploying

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
   git clone https://github.com/gmiszori/mensa.miszori.dev && cd mensa.miszori.dev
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

### Versions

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
address or any request header. Docker keeps at most 30 MB of logs per container.
To try the production setup locally, start the proxy first with `PUBLIC_BIND_IP=127.0.0.1` and
`MENSA_DOMAIN=localhost` in its `.env`. Without a `.env` here, Caddy then serves https://localhost
with a local certificate.

### Configuration (`.env`)

| Variable | Default | |
|----------|---------|--|
| `DOMAIN` | `localhost` | The domain Caddy serves and gets the certificate for. Must match `MENSA_DOMAIN` in the proxy. |
| `STATS` | `off` | `on`: the page sends its anonymous daily usage report, and the settings offer to turn it off. Turn it on once the privacy policy describes it. |
| `CF_ACCESS_TEAM`, `CF_ACCESS_AUD` | (none) | The Cloudflare Access team and the AUD tag of the application guarding `/admin`. Without both, there is no admin page. |

### Admin page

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

## Security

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
- **Limited admin buttons.** All that `/admin` can do is fetch menus and failed photos again, only
  from the known sources. The buttons need the same login and work only from the page itself, so
  another website can't press them. One refresh runs at a time, and after everything was fetched
  three times in a row, the next is possible about every 3 minutes, so even a stolen login can't
  flood the sources. Requests without a login are logged at most once a minute.
- **No accounts, no personal data.** Nothing on the server can be changed from outside:
  refreshes run on the timer, or when started on the admin page. Responses from the sources are size-limited. The logs leave
  out visitors' addresses and all request headers, so nothing personal is stored. The same goes
  for `data/monitor.json`: requests are counted by kind of route, status and duration only.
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

## Contributing

Feedback, fixes and ideas are very welcome: this is an app for students, and the best changes fix
something that bothers many of them. [CONTRIBUTING.md](CONTRIBUTING.md) shows how to start, for
example by adding a canteen, which needs no programming.

## License

[MIT](LICENSE)
