# How it works

```
                                          hourly and when canteens open
Browser ─► proxy ─► Caddy (HTTPS) ─► Mensaplan Zürich ◄──────────── ETH menu API
                                     (Go, one binary) ◄──────────── app.food2050.ch (UZH and other ZFV canteens)
                                            │
                                            └─ data/menus.json, data/photos/, data/monitor.json, data/logs/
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
   on any menu are deleted after each refresh. When a FOOD2050 canteen has deleted a photo (404),
   usually to replace it, its menus are fetched again right away to find the new one, once per
   deleted photo.

| Directory | What |
|-----------|------|
| `main.go` | Starts everything: the refresher in the background and the web server. |
| `internal/catalog/` | The list of canteens (`canteens.json`): name, campus, address and where each menu comes from. **Add or fix a canteen here.** |
| `internal/menu/` | The data model (day, meal, dish), the store that saves `data/menus.json`, and clean-up of allergen names and ALL-CAPS names. |
| `internal/eth/` | Reads ETH's weekly menu plans in English and German. |
| `internal/food2050/` | Reads FOOD2050 weekly pages and dish pages (prices, photo, nutrition values) by decoding the Next.js data in them. |
| `internal/refresh/` | Runs both sources on a timer and writes into the store. |
| `internal/photos/` | Downloads, resizes and caches dish photos. It serves only photos of dishes on the menus. |
| `internal/monitor/` | Counts requests (by kind of route, status and duration), memory and CPU per minute for 7 days, and daily totals for 90 days, saved in `data/monitor.json`. Keeps the latest warnings and errors in memory, and those of the last 30 days in `data/logs/`. Nothing about visitors. |
| `internal/stats/` | Receives the anonymous usage reports (`POST /api/stats`) and checks them against the fixed list of fields. |
| `internal/admin/` | The admin page (`/admin`): the check of the Cloudflare Access token, the page in the site's design, its buttons that fetch menus and photos again (`manage.go`), and its charts (`admin.js`, from `/admin/data.json`), which zoom and scroll. |
| `internal/web/` | The web server: routes, all texts in English and German, the page template, and `static/` (CSS, JavaScript, fonts). |
| `test/browser/` | Browser tests of `app.js` and `sw.js` in Chrome and WebKit, with Playwright, and the test site they run against. |
| `docs/` | These documents; the demo GIF; `og-image.html`, the source of the image shown when a link to the site is shared; and `launch-image.html`, the source of the images an iPhone shows while the app added to the home screen starts (`npm run launch-images` in `test/browser`). |

## Routes

`/` is the page (`?day=YYYY-MM-DD&meal=lunch|dinner`).
`/photos/<key>.jpg` and `/photos/<key>-large3.jpg` serve photos. `/api/days` lists a short hash
of each offered day's page, which changes whenever its menus (or photos) do; the offline copies
use it to see with one small request which saved days are current. `/healthz` answers while the
server runs (Docker's health check uses it), shows the running version and lists sources that haven't refreshed for 6 hours
as `stale`. It also lists FOOD2050 menu pages that have loaded without any dishes in three
refreshes in a row as `empty` (`canteen/meal`, e.g. `uzh-obere-mensa/lunch`): such a menu has
most likely moved to a new address. Waiting for three refreshes (one to three hours) skips the
few minutes in which FOOD2050 sometimes answers with empty weeks. It is public, so an outside uptime monitor can watch it too, and alert
when it doesn't contain `"stale": []` (or `"empty": []`).

`/admin` is the operator's page, behind a login (see [Admin page](deploying.md#admin-page)): the server's
load (requests, server errors, page time, memory and CPU over 24 hours or 7 days), the refreshes
of the last 7 days with every menu page's result, photos whose download fails and why, totals per day for
90 days, the anonymous usage statistics (with the browsers of yesterday, of this week and on average per weekday), and the latest warnings and errors. *Acknowledge* marks those up to now as seen: *Health* is then green again, unless something fails right now or a new error comes. The page updates itself every minute. Under *Manage*, buttons fetch the menus of one canteen,
all that failed or everything again at once, and photos whose download failed (one refresh at
a time, and only so many in a row). With `STATS=on`,
`POST /api/stats` receives the page's daily usage report.
