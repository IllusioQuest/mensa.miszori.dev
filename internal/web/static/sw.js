// The service worker: keeps the menus of every day the site offers (up to ten) in this browser,
// so the site opens and works without a connection (on a train, in a basement canteen).
//
// While online, app.js sends it the days the picker offers, and it saves, in this order:
//   1. the pages and the CSS, JavaScript and fonts (a few hundred KB, a second or two),
//   2. the small photos (about 8 KB each, a few MB in all),
//   3. the large photos (about 75 KB each, some 30 MB in all), one at a time and at low priority.
// Each step goes from the closest day to the latest. Whenever the visitor opens a dish, saving
// pauses for a moment, so its photo has the connection to itself and the dish opens smoothly.
// Phones stop service workers soon after the browser goes to the background, so the important
// parts come first; whatever was missed is fetched on the next visit. A page is fetched again
// only when its menus changed (see latestHashes); photos never change, so only new ones are
// fetched.
//
// Pages live in one cache, photos in another. A photo is kept as long as a saved page shows it,
// so a day's photos go once the day has passed or the site no longer offers it.
//
// Opening the site, this worker asks the server first whether the saved page is current, and
// opens it with the newest menus when the server answers within OPEN_WAIT (openedPage). Without
// an answer in time, the saved page opens; app.js then asks this worker whether it is current
// (refreshPage); until the server answers, it treats the visitor as offline, and if the menus
// changed, it shows what changed. Switching to another saved day, this worker asks the server
// first too (checkedPage). Both are quick, as the server lists a short hash of every day's page
// in one small answer. Days that weren't saved come from the network. Photos and static files
// come from the saved copy first, since they never change.
'use strict';

const HOUR = 60 * 60 * 1000;
const PAGES = 'mp-pages';
const PHOTOS = 'mp-photos';
const STATIC_PREFIX = 'mp-static-'; // + the static files' version, see staticVersion in server.go

// Every download this worker makes for saving gets SAVE_WAIT at most, and is read to the end
// before it goes into a cache (see download). In flight mode, iPhones don't fail a request but
// keep it waiting: without a limit, a photo being saved when the connection went would hold up
// all saving after it (see save) for as long as this worker runs.
const SAVE_WAIT = 20000;

// download fetches url for saving, all of it, within SAVE_WAIT. It answers a copy whose body is
// already complete, null when the server answered with an error, and throws when the network
// fails or takes too long.
async function download(url, options = {}) {
  const response = await fromServer(url, { ...options, signal: AbortSignal.timeout(SAVE_WAIT) });
  if (!response.ok) return null;
  const body = await response.blob();
  return new Response(body, { status: response.status, statusText: response.statusText, headers: response.headers });
}

// Today in Zurich as YYYY-MM-DD, like the server's dates.
function today() {
  const parts = Object.fromEntries(new Intl.DateTimeFormat('en', {
    timeZone: 'Europe/Zurich', year: 'numeric', month: '2-digit', day: '2-digit',
  }).formatToParts(new Date()).map((p) => [p.type, p.value]));
  return `${parts.year}-${parts.month}-${parts.day}`;
}
// The server's protective headers (see securityHeaders in server.go), kept with a saved page so
// it is just as protected offline.
const SECURITY_HEADERS = ['Content-Security-Policy', 'X-Content-Type-Options', 'Referrer-Policy', 'Permissions-Policy'];
const pageURL = (day) => new URL(`/?day=${day}`, self.location).href;
const dayOf = (url) => new URL(url).searchParams.get('day');
// Large photos are named -large plus a number (see LargeSuffix in photos.go).
const photosOn = (html) => (html.match(/\/photos\/[0-9a-f]+(?:-large\d*)?\.jpg/g) || [])
  .map((path) => new URL(path, self.location).href);

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil((async () => {
  await self.clients.claim();
  // The first version kept a cache per day.
  for (const key of await caches.keys()) {
    if (key.startsWith('mp-day-')) await caches.delete(key);
  }
})()));

// ---------- the connection ----------
//
// Whether the server can be reached: 'online', 'offline', or 'unknown' until a request tells,
// each time this worker starts. In flight mode iPhones still say they are online, so the
// device's word (navigator.onLine) only counts when it says offline; otherwise requests tell:
// a failure, or no answer in time, means offline; an answer to a request no cache can answer
// (a page, /api/days) means online. Every open page is told when it changes (see the
// connection in app.js), and app.js has it ask the server again every 10 s while in view (see
// probe). While offline, nothing waits for the network: saved pages come at once, and photos
// and static files that aren't saved fail at once.

let connection = 'unknown';
function setConnection(state) {
  if (state === connection) return;
  connection = state;
  self.clients.matchAll({ type: 'window' }).then((clients) => {
    for (const client of clients) client.postMessage({ connection: state });
  }).catch(() => {});
}
function isOffline() {
  if (self.navigator.onLine === false) setConnection('offline');
  return connection === 'offline';
}

// fromServer fetches from the server, noting what that tells about the connection (see above).
// With live, the request is one no cache answers, so an answer means online. A request the page
// called off (switching to another day, say) tells nothing; any other failure, running out of
// time included, means offline. Which it was is told by the page's request, not by the error:
// Safari calls both an AbortError.
async function fromServer(request, options = undefined, live = false) {
  try {
    const response = await fetch(request, options);
    if (live) setConnection(response.status >= 500 ? 'offline' : 'online');
    return response;
  } catch (error) {
    if (!(request instanceof Request && request.signal?.aborted)) setConnection('offline');
    throw error;
  }
}

// ---------- checking ----------
//
// The server gives each day's page a short hash (data-hash on <body>) that changes whenever
// what the page shows does: a dish, a photo that arrives later, the days in the picker, or the
// site itself after a deploy. /api/days lists the current hash of every day, a few hundred
// bytes, so one small request tells which saved pages are current. Each saved page keeps its
// hash in the x-hash header. Switching days and saving use an answer for FRESH, so switching
// back and forth doesn't ask again each time; the checks of the page opened (openedPage,
// refreshPage) always ask, as an answer from before may be from yesterday, and the answer also
// tells app.js whether the server can be reached.

const FRESH = 60 * 1000;
let hashes = null; // { at, days: { day: hash } }, the server's last answer
let asking = null; // the request under way, shared by all who wait for it
const hashOf = (html) => html.match(/<body[^>]*?\sdata-hash="([0-9a-f]+)"/)?.[1];

// latestHashes is the server's hash of each day it offers, or null when it doesn't answer
// (within NETWORK_WAIT) or the device says it is offline. With fresh, an answer from before
// this call won't do, and the server is asked even when it couldn't be reached before: that is
// how the connection is checked again (see probe).
function latestHashes(fresh = false) {
  if (self.navigator.onLine === false) {
    setConnection('offline');
    return Promise.resolve(null);
  }
  if (!fresh && connection === 'offline') return Promise.resolve(null);
  if (!fresh && hashes && Date.now() - hashes.at < FRESH) return Promise.resolve(hashes.days);
  asking ||= fromServer('/api/days', { cache: 'no-store', signal: AbortSignal.timeout(NETWORK_WAIT) }, true)
    .then((response) => (response.ok ? response.json() : null))
    .then((days) => {
      if (!days || typeof days !== 'object') return null;
      hashes = { at: Date.now(), days };
      return days;
    })
    .catch(() => null)
    .finally(() => { asking = null; });
  return asking;
}

// fetchPage fetches a day's page from the server. With the hash the page should have, that
// hash is added to the address, so Cloudflare, which may keep a page for a minute, can't
// answer with a copy from before the change (the server ignores it). With signal, the caller
// gives up when it aborts (see openedPage); that only means the server was slow, not offline,
// as it just answered.
function fetchPage(day, hash, signal = null) {
  const url = hash ? `${pageURL(day)}&h=${hash}` : pageURL(day);
  if (signal) return fromServer(new Request(url, { cache: 'no-store', signal }), undefined, true);
  return fromServer(url, { cache: 'no-store', signal: AbortSignal.timeout(SAVE_WAIT) }, true);
}

// ---------- saving ----------

const isDay = (d) => typeof d === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(d);

// Saves run one after another, so two open tabs don't download the same photos twice.
let saving = Promise.resolve();
self.addEventListener('message', (e) => {
  if (isDay(e.data?.refresh)) {
    e.waitUntil(refreshPage(e.data.refresh).then((answer) => e.ports[0]?.postMessage(answer)));
    return;
  }
  // The connection as this worker knows it, and with probe, as the server's answer (or its
  // silence) tells now (see probe in app.js).
  if (e.data?.connection === true) {
    e.ports[0]?.postMessage(connection);
    return;
  }
  if (e.data?.probe === true) {
    e.waitUntil(latestHashes(true).then(() => e.ports[0]?.postMessage(connection)));
    return;
  }
  // Which days can open offline (see reachable in app.js).
  if (e.data?.savedDays === true) {
    e.waitUntil(savedDays().then((days) => e.ports[0]?.postMessage(days)));
    return;
  }
  const days = e.data?.save;
  if (!Array.isArray(days) || !days.every(isDay)) return;
  const version = /^[0-9a-f]+$/.test(e.data.version) ? e.data.version : undefined;
  saving = saving.then(() => save([...days].sort(), version)).catch(() => { /* offline or flaky: next time */ });
  e.waitUntil(saving);
});

// save saves the pages of days, then their photos, each from the first day to the last. version
// is that of the static files the page asking knows to be current: its own, or a newer one
// refreshPage saved since it opened (see savedVersion in app.js).
async function save(days, version) {
  if (isOffline()) return;
  const pages = await caches.open(PAGES);
  const latest = await latestHashes();
  for (const day of days) await savePage(pages, day, false, latest);
  // After a deploy, pages saved within the hour still use the old CSS and JavaScript (and
  // behave like the old version offline): fetch them again, so all match the current one.
  const versions = await pageVersions();
  const newest = version || [...versions.values()].sort((a, b) => b.saved - a.saved)[0]?.version;
  for (const day of days) {
    if (versions.get(day) && versions.get(day).version !== newest) await savePage(pages, day, true);
  }
  await removePages(days);
  await pruneStatic();
  const { photos, wanted, have } = await prunePhotos();
  const missing = [...wanted].filter((url) => !have.has(url));
  await inParallel(missing.filter((url) => !url.includes('-large')), 4, (url) => savePhoto(photos, url));
  await inParallel(missing.filter((url) => url.includes('-large')), 1, (url) => savePhoto(photos, url));
}

// savePage saves one day's page, and with it the static files, unless the saved copy is
// current (or force is set): its hash is the one in latest, the server's hashes. Without
// those (the server didn't answer), a copy saved within the last hour counts as current.
// Pages saved without the security headers (by the first versions) are saved again.
async function savePage(pages, day, force = false, latest = null) {
  await storing.get(day); // a new copy checkedPage is still saving
  const saved = await pages.match(pageURL(day));
  if (!force && saved && saved.headers.has('Content-Security-Policy')) {
    if (latest?.[day] ? saved.headers.get('x-hash') === latest[day] : Date.now() - Number(saved.headers.get('x-saved')) < HOUR) return;
  }
  const response = await fetchPage(day, latest?.[day]);
  // A redirect means the day has passed.
  if (!response.ok || response.redirected) return;
  await storePage(pages, day, response);
}

// storePage saves a page fetched from the server, as saved at the time given, and returns its
// HTML, or undefined if it wasn't saved. The page's static files are saved first, and the page
// only once all of them are: a page saved without its JavaScript would open offline without it,
// waiting for a file that never comes (phones stop this worker at any time, e.g. when the app
// is closed, so nothing is left for later).
async function storePage(pages, day, response, saved = Date.now()) {
  const html = await response.text();
  if (!(await saveStatic(html))) return undefined;
  const headers = pageHeaders(response.headers);
  headers.set('x-saved', String(saved));
  if (hashOf(html)) headers.set('x-hash', hashOf(html));
  await pages.put(pageURL(day), new Response(html, { headers }));
  return html;
}

// refreshPage checks a day's page for app.js, which is showing the saved copy. When the
// server's hash is the saved copy's, it is current; otherwise the page is fetched again and
// saved. It answers {online: false} when the server can't be reached, else whether the menus
// differ from the copy shown (see menusChanged) and, for a newer copy, the version of the
// static files it uses and the copy shown (before), for app.js to show only what changed.
async function refreshPage(day) {
  try {
    const pages = await caches.open(PAGES);
    const shown = await pages.match(pageURL(day));
    const latest = await latestHashes(true);
    if (!latest) return { online: false }; // see connection
    if (shown && latest[day] && shown.headers.get('x-hash') === latest[day]) return { online: true, changed: false };
    const response = await fetchPage(day, latest[day]);
    if (response.status >= 500) return { online: false };
    // A redirect means the day has passed while the page was open: reloading takes care of it.
    if (!response.ok || response.redirected) return { online: true, changed: true, reload: true };
    const html = await storePage(pages, day, response);
    if (!html) return { online: true, changed: false }; // not saved: the copy shown stays
    saving = saving.then(pruneStatic).catch(() => {});
    const before = shown && await shown.text();
    const changed = !before || menusChanged(before, html);
    return { online: true, changed, version: versionOf(html), ...(changed && before && { before }) };
  } catch {
    return { online: false };
  }
}

// menusChanged says whether a newer copy of a page shows other menus than the copy shown: a
// changed dish, a photo that came later, other days in the picker (see menusHash in
// server.go). A newer version of the site alone (a deploy) doesn't count: app.js would have to
// load the page again, just as it opened. The copy shown stays, and the newer one, saved now,
// opens on the next start. Copies saved before pages had data-menus are compared by content.
const menusOf = (html) => html.match(/<body[^>]*?\sdata-menus="([0-9a-f]+)"/)?.[1];
function menusChanged(shown, html) {
  if (menusOf(shown) && menusOf(html)) return menusOf(shown) !== menusOf(html);
  return content(shown) !== content(html);
}

// content is the part of a page that matters for comparing two copies: the menus and the list
// of days. Not the footer, whose time changes with every refresh of the server, or the meal
// shown first, which depends on the time of day.
function content(html) {
  return [
    html.slice(html.indexOf('<main'), html.indexOf('</main>')),
    html.match(/<nav class="day-list"[\s\S]*?<\/nav>/)?.[0],
  ].join('\n');
}

// quietUntil is when saving may go on after the visitor opened a dish (see photo).
let quietUntil = 0;
const QUIET = 3000;

async function savePhoto(photos, url) {
  while (Date.now() < quietUntil) await new Promise((resolve) => setTimeout(resolve, quietUntil - Date.now()));
  // A network failure stops this save (see inParallel): with the connection gone, the next
  // photos would only wait for their SAVE_WAIT too. The next save goes on from here.
  const response = await download(url, { priority: 'low' });
  if (response) await photos.put(url, response);
}

// The version of the static files a page uses: the ?v= of its links, see staticVersion in
// server.go.
const versionOf = (html) => html.match(/\/static\/app\.js\?v=([0-9a-f]+)/)?.[1];

// pageVersions maps each saved day to the version of the static files its page uses and when
// it was saved.
async function pageVersions() {
  const pages = await caches.open(PAGES);
  const versions = new Map();
  for (const request of await pages.keys()) {
    const page = await pages.match(request);
    if (page) versions.set(dayOf(request.url), { version: (await pageInfo(request.url, page)).version, saved: Number(page.headers.get('x-saved')) });
  }
  return versions;
}

// pageInfo is what the saved page at url uses: the version of its static files and its photos. Saving
// asks for it on every page shown, so it is read from each page only once and kept while this
// worker runs, until the page is saved again (by its x-saved time): reading all ten pages each
// time took some 50 ms on a mid-range phone, in which this worker answered nothing else, not
// even the photos of the day being switched to.
const infos = new Map(); // page address -> { saved, version, photos }
async function pageInfo(url, page) {
  const saved = page.headers.get('x-saved');
  let info = infos.get(url);
  if (!info || info.saved !== saved) {
    const html = await page.clone().text();
    info = { saved, version: versionOf(html), photos: photosOn(html) };
    infos.set(url, info);
  }
  return info;
}

// saveStatic saves the CSS, JavaScript, icons and fonts the page uses, once per version of
// the static files, and says whether all of them are saved now.
async function saveStatic(html) {
  const version = versionOf(html);
  if (!version) return false;
  const name = STATIC_PREFIX + version;
  const cache = await caches.open(name);
  // Not the launch images (see launchImages in server.go): the page doesn't show them, and
  // there are some 24.
  const urls = new Set((html.match(/\/static\/[^"'\s]+/g) || [])
    .filter((path) => !path.startsWith('/static/launch/'))
    .map((path) => new URL(path, self.location).href));
  try {
    // The fonts are linked from app.css, relative to it.
    for (const css of [...urls].filter((url) => new URL(url).pathname.endsWith('.css'))) {
      const text = await (await cache.match(css) || await download(css))?.text();
      if (text === undefined) return false;
      for (const [, path] of text.matchAll(/url\(['"]?([^'")]+)['"]?\)/g)) urls.add(new URL(path, css).href);
    }
    for (const url of urls) {
      if (await cache.match(url)) continue;
      const response = await download(url);
      if (!response) return false;
      await cache.put(url, response);
    }
    return true;
  } catch {
    return false; // offline or flaky: next time
  }
}

// pruneStatic deletes the static files of versions no saved page uses any more. Those a saved
// page still uses stay, so it keeps working offline until it is saved again.
async function pruneStatic() {
  const used = new Set([...(await pageVersions()).values()].map((v) => STATIC_PREFIX + v.version));
  for (const key of await caches.keys()) {
    if (key.startsWith(STATIC_PREFIX) && !used.has(key)) await caches.delete(key);
  }
}

// removePages deletes the pages of days that have passed and, when keep isn't empty, of days
// not in it, and says whether it deleted any. Their photos go with prunePhotos.
async function removePages(keep) {
  const now = today();
  const pages = await caches.open(PAGES);
  let removed = false;
  for (const request of await pages.keys()) {
    const day = dayOf(request.url);
    if (day < now || (keep.length > 0 && !keep.includes(day))) removed = await pages.delete(request) || removed;
  }
  return removed;
}

// prunePhotos deletes the photos no saved page shows any more. It returns the photo cache, the
// photos the saved pages show (by day, the earliest first), and those that were in the cache.
async function prunePhotos() {
  const pages = await caches.open(PAGES);
  const wanted = new Set();
  for (const day of await savedDays()) {
    const page = await pages.match(pageURL(day));
    if (page) for (const url of (await pageInfo(pageURL(day), page)).photos) wanted.add(url);
  }
  const photos = await caches.open(PHOTOS);
  const have = new Set((await photos.keys()).map((r) => r.url));
  for (const url of have) {
    if (!wanted.has(url)) await photos.delete(url);
  }
  return { photos, wanted, have };
}

// inParallel runs work for every item, at most limit at a time. When work fails, the items not
// started yet are dropped, and it fails too.
async function inParallel(items, limit, work) {
  const queue = [...items];
  await Promise.all(Array.from({ length: limit }, async () => {
    while (queue.length) {
      try {
        await work(queue.shift());
      } catch (error) {
        queue.length = 0;
        throw error;
      }
    }
  }));
}

// ---------- answering requests ----------

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== 'GET' || url.origin !== self.location.origin) return;
  // Pages: opened, or fetched by app.js to switch days in place (see switchDay).
  if (url.pathname === '/' && (e.request.mode === 'navigate' || e.request.headers.get('X-Mensaplan-Page') === '1')) {
    e.respondWith(page(e, url));
  } else if (url.pathname.startsWith('/photos/')) {
    e.respondWith(photo(e.request));
  } else if (url.pathname.startsWith('/static/')) {
    e.respondWith(staticFile(e.request));
  }
});

// staticFile answers with a saved static file, or else from the network: then it fails at once
// while offline, and after SAVE_WAIT at the latest.
async function staticFile(request) {
  const saved = await caches.match(request, { ignoreVary: true });
  if (saved) return saved;
  if (isOffline()) return Response.error();
  return fromServer(request, { signal: AbortSignal.timeout(SAVE_WAIT) }).catch(() => Response.error());
}

// photo answers from the saved photos, or else from the network. A photo from the network is
// kept too, so a photo the visitor opened isn't downloaded again by the next save. A photo not
// saved yet fails at once while offline, and when the network doesn't answer in time
// (iPhones in flight mode keep the request waiting): within NETWORK_WAIT while the server can
// be reached, PHOTO_WAIT while that isn't known yet, so the menus aren't held up long when
// the site opens offline (see photosSettled in app.js). app.js then shows the dish without a
// photo instead of an empty square (see dropPhoto).
const PHOTO_WAIT = 1000;

async function photo(request) {
  if (request.url.includes('-large')) quietUntil = Date.now() + QUIET;
  const photos = await caches.open(PHOTOS);
  const saved = await photos.match(request, { ignoreVary: true });
  if (saved) return saved;
  if (isOffline()) return Response.error();
  const network = fromServer(request, { signal: AbortSignal.timeout(SAVE_WAIT) });
  const slow = new Promise((resolve) => setTimeout(resolve, connection === 'online' ? NETWORK_WAIT : PHOTO_WAIT, null));
  const response = (await Promise.race([network.catch(() => null), slow])) || Response.error();
  // Kept once it has come in full (see SAVE_WAIT).
  if (response.ok) {
    response.clone().blob()
      .then((body) => photos.put(request, new Response(body, { headers: response.headers })))
      .catch(() => {});
  }
  return response;
}

// page answers with the saved copy of the day when there is one, once checked: opening the site
// (see openedPage) or switching days in place (see checkedPage); offline at once. Without the
// day in the address, that is the first saved day,
// the one the server would show too. Other days come from the network, falling back to the first
// saved day when that fails or takes too long: a server error (during a deploy, say) counts as
// failing, and so does no answer within NETWORK_WAIT, since in flight mode iPhones don't fail the
// request, they keep waiting for a connection. While offline (see the connection), the network
// isn't tried at all.
//
// The saved days that have passed are deleted, with their photos, only once the page is
// answered: opening the site waits for nothing else (savedDays leaves them out meanwhile).
const NETWORK_WAIT = 3000;

function page(e, url) {
  const answer = answerPage(e, url);
  e.waitUntil(answer.catch(() => {})
    .then(() => removePages([]))
    .then((removed) => removed && prunePhotos())
    .catch(() => {}));
  return answer;
}

async function answerPage(e, url) {
  const days = await savedDays();
  const day = url.searchParams.get('day') || days[0];
  const offline = isOffline() || e.request.headers.get('X-Mensaplan-Offline') === '1';
  if (days.includes(day)) {
    if (offline) return savedPage(day, false, days);
    return e.request.headers.get('X-Mensaplan-Page') === '1' ? checkedPage(e, day) : openedPage(e, day, days);
  }
  const network = offline ? Promise.reject(new Error('offline')) : fromServer(e.request, undefined, true);
  const slow = new Promise((resolve) => setTimeout(resolve, NETWORK_WAIT, 'slow'));
  const first = await Promise.race([network.catch(() => null), slow]);
  if (first instanceof Response && first.status < 500) return first;
  // A day that isn't saved: go to the first saved day instead, keeping the meal.
  if (days.length > 0) {
    const meal = url.searchParams.get('meal');
    return Response.redirect(new URL(meal ? `/?meal=${encodeURIComponent(meal)}` : '/', self.location).href, 302);
  }
  // Nothing saved: wait for the network after all.
  return network.catch(() => Response.error());
}

// checkedPage answers app.js switching to a saved day. It asks the server for the hashes first
// (an answer from the last minute will do), waiting at most CHECK_WAIT, mostly while the old
// menus fade out anyway:
//   - the saved copy is current: it, as a page that needs no further check;
//   - it isn't: the new page from the server, saved too (app.js shows the placeholders while
//     it comes, as for a day that wasn't saved);
//   - no answer in time, or the new page doesn't come: the saved copy, for app.js to check
//     as when the site opens (see refreshPage).
// While offline (see the connection), or when app.js says the device is (X-Mensaplan-Offline),
// the saved copy comes at once: this worker's navigator.onLine doesn't always agree with the
// page's.
const CHECK_WAIT = 300;
const RECHECK_AFTER = 10 * 1000;
const storing = new Map(); // day -> the new copy being saved

async function checkedPage(e, day) {
  const pages = await caches.open(PAGES);
  const saved = await pages.match(pageURL(day));
  // An answer from more than RECHECK_AFTER ago is used, but the server is asked again meanwhile,
  // so a connection lost since (flight mode, which iPhones don't report) shows soon.
  if (hashes && Date.now() - hashes.at > RECHECK_AFTER) latestHashes(true);
  const latest = await Promise.race([latestHashes(), new Promise((resolve) => setTimeout(resolve, CHECK_WAIT, null))]);
  const want = latest?.[day];
  if (!want) return savedPage(day);
  if (saved.headers.get('x-hash') === want) return savedPage(day, true);
  try {
    const response = await fetchPage(day, want);
    if (!response.ok || response.redirected) return savedPage(day);
    return await keepNewPage(e, pages, day, response);
  } catch {
    return savedPage(day);
  }
}

// openedPage answers opening the site (or loading it again) with a saved day. Like checkedPage,
// it asks the server first, but always (an answer from before won't do, it may be from
// yesterday) and for at most OPEN_WAIT all in all, the new page included:
//   - the saved copy is current: it, as a page that needs no further check;
//   - it isn't: the new page from the server, saved too, so the site opens with the newest
//     menus instead of showing them a moment after it opened;
//   - no answer in time, or the new page doesn't come in time: the saved copy, for app.js to
//     check (see refreshPage). Meanwhile iPhones show the launch image.
const OPEN_WAIT = 1000;

async function openedPage(e, day, days) {
  const signal = AbortSignal.timeout(OPEN_WAIT);
  const timeUp = new Promise((resolve) => signal.addEventListener('abort', () => resolve(null), { once: true }));
  const want = (await Promise.race([latestHashes(true), timeUp]))?.[day];
  if (!want) return savedPage(day, false, days);
  const pages = await caches.open(PAGES);
  const saved = await pages.match(pageURL(day));
  if (saved.headers.get('x-hash') === want) return savedPage(day, true);
  try {
    const response = await fetchPage(day, want, signal);
    if (!response.ok || response.redirected) return savedPage(day, false, days);
    return await keepNewPage(e, pages, day, response);
  } catch {
    return savedPage(day, false, days);
  }
}

// keepNewPage answers with a page that just came from the server, read to the end, and saves
// it like any page: right away rather than after the photos being saved, but not waited for, as
// its static files might take a moment. Saving the days meanwhile (app.js asks for it as soon as
// the day shows) waits for it, see savePage.
async function keepNewPage(e, pages, day, response) {
  const headers = pageHeaders(response.headers);
  const html = await response.text();
  const stored = storePage(pages, day, new Response(html, { headers })).then(() => {
    saving = saving.then(pruneStatic).catch(() => {});
  }, () => {}).finally(() => { if (storing.get(day) === stored) storing.delete(day); });
  storing.set(day, stored);
  e.waitUntil(stored);
  return new Response(html, { headers });
}

// savedPage is the saved page of a day. Unless the server just confirmed it is current, it is
// marked with data-saved, the time it was saved, so app.js knows to check it, and
// data-saved-days, the days it can offer until then (days, if the caller has them already).
async function savedPage(day, current = false, days = null) {
  const saved = await (await caches.open(PAGES)).match(pageURL(day));
  let html = await saved.text();
  if (!current) {
    const offered = (days || await savedDays()).join(' ');
    html = html.replace('<body ', `<body data-saved="${Number(saved.headers.get('x-saved'))}" data-saved-days="${offered}" `);
  }
  return new Response(html, { headers: pageHeaders(saved.headers) });
}

// pageHeaders is the content type plus the security headers copied from the given ones.
function pageHeaders(from) {
  const headers = new Headers({ 'Content-Type': 'text/html; charset=utf-8' });
  for (const name of SECURITY_HEADERS) {
    if (from.has(name)) headers.set(name, from.get(name));
  }
  return headers;
}

// savedDays lists the days with a saved page, in order, but not those that have passed, which
// removePages deletes (see page).
async function savedDays() {
  const now = today();
  return (await (await caches.open(PAGES)).keys()).map((r) => dayOf(r.url)).filter((day) => day >= now).sort();
}
