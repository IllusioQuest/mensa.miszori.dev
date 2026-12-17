// Mensaplan Zürich in the browser.
//
// The server renders the same page for everyone: every menu of the day, every text in English
// and German. The visitor's settings live in localStorage ("mp"); the only thing that leaves
// the browser is the anonymous daily usage report (see sendStats), which says which features
// are on, never what is chosen in them. This script:
//   1. applies them when the page loads (boot.js has already set language and theme): prices,
//      filters, budget, favourite (or nearest) canteens first, starred dishes marked and first,
//   2. filters instantly (search, lunch/dinner, and the diet, campus, allergen and "open now"
//      settings) by hiding elements,
//   3. opens one dish at a time, animated, centred on screen, with its photo large,
//   4. applies settings the moment they change and saves them,
//   5. lets sw.js keep every day the picker offers for use offline.
(() => {
  'use strict';

  // Whether the server can be reached, as sw.js tells (see the connection, further down):
  // 'online', 'offline' or 'unknown'. Offline also when the device says so.
  let connection = 'unknown';
  const offlineNow = () => navigator.onLine === false || connection === 'offline';

  const body = document.body;
  const root = document.documentElement;
  const allTexts = JSON.parse(body.dataset.texts || '{}'); // {en: {...}, de: {...}}
  const grid = document.getElementById('canteens');
  const topbar = document.getElementById('topbar');
  // The day's canteens, and whether the day is today; both change when another day is picked
  // (see switchDay). Today is decided here rather than by the server, because a page saved for
  // offline use (sw.js) may be shown on a later day.
  let cards = [...document.querySelectorAll('.canteen')];
  let isToday = body.dataset.date === zurichDate();
  const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');

  // ---------- the settings, kept in this browser only ----------

  // The settings carry their format's version, settings.v. A visitor's saved settings may be
  // from any earlier version, so on load they are brought up to date one step at a time,
  // never thrown away. To change the format: add a step to MIGRATIONS and raise
  // SETTINGS_VERSION. boot.js reads lang and theme before this runs, so those two keep their
  // meaning in every version.
  const SETTINGS_VERSION = 2;
  const MIGRATIONS = {
    // 0, settings saved before they had a version: the same format as version 1, which added
    // the nutrition setting (off unless set).
    0: (s) => s,
    // 1: the "always show nutrition" setting is gone.
    1: (s) => {
      delete s.nutrition;
      return s;
    },
  };

  function readSettings() {
    let parsed = {};
    try {
      parsed = JSON.parse(localStorage.getItem('mp') || '{}');
    } catch { /* storage unavailable or broken: defaults */ }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) parsed = {};
    // Settings from a newer version (after a rollback) are kept as they are: this version
    // uses what it knows and ignores the rest.
    for (let v = Number.isInteger(parsed.v) ? parsed.v : 0; v < SETTINGS_VERSION; v++) {
      parsed = MIGRATIONS[v](parsed);
      parsed.v = v + 1;
    }
    return parsed;
  }

  function saveSettings() {
    try { localStorage.setItem('mp', JSON.stringify(settings)); } catch { /* not saved, still applied */ }
  }

  const settings = readSettings();
  for (const key of ['campuses', 'hide', 'fav', 'star']) {
    if (!Array.isArray(settings[key])) settings[key] = [];
  }
  // The language is saved only once the visitor picks one; until then it follows the browser
  // (boot.js has set <html lang> to it), so other settings don't save it in passing.
  if (settings.lang !== 'de' && settings.lang !== 'en') delete settings.lang;
  const browserLang = root.lang === 'de' ? 'de' : 'en';
  const language = () => settings.lang || browserLang;

  // A mode is a hidden variant of the page (see modes in i18n.go), which the visitor has to
  // find: some texts change, and the dish photos show as ASCII art. Like the language, it is
  // kept in the settings and never sent to the server; boot.js sets <html data-mode> before
  // anything is drawn. '' is the page without a mode.
  const MODES = ['informatiker'];
  const mode = () => (MODES.includes(settings.mode) ? settings.mode : '');
  // The Informatiker mode writes umlauts as ae, oe and ue (see nerdText).
  const UMLAUTS = { ä: 'ae', ö: 'oe', ü: 'ue', Ä: 'Ae', Ö: 'Oe', Ü: 'Ue' };
  const asciiUmlauts = (s) => s.replace(/[äöüÄÖÜ]/g, (c) => UMLAUTS[c]);

  // ---------- texts in both languages ----------
  //
  // Every text on the page is there in English and German, each in a <span lang>; app.css
  // shows the spans of the page's language. Texts this script writes follow the same rule, so
  // switching the language only has to change <html lang> and a few attributes. The same goes
  // for modes: a text a mode changes is there in every mode, each in a <span data-mode-text>,
  // and app.css shows those of <html data-mode>.

  // textIn is a text in a language and mode: the mode's own, where it has one.
  const textIn = (lang, key, m = mode()) => allTexts.modes?.[m]?.[lang]?.[key] ?? allTexts[lang]?.[key] ?? '';
  const modesOf = (key) => MODES.filter((m) => ['en', 'de'].some((lang) => allTexts.modes?.[m]?.[lang]?.[key] !== undefined));

  function setText(el, key, count) {
    const spans = (m) => ['en', 'de'].map((lang) => Object.assign(document.createElement('span'), {
      lang, textContent: textIn(lang, key, m).replace('%d', count),
    }));
    const changed = modesOf(key);
    if (changed.length === 0) {
      el.replaceChildren(...spans(''));
      return;
    }
    el.replaceChildren(...['', ...changed].map((m) => {
      const variant = document.createElement('span');
      variant.dataset.modeText = m;
      variant.append(...spans(m));
      return variant;
    }));
  }

  // shownText is the text of el as it shows in a language and the page's mode.
  const shownText = (el, lang) => (el.querySelector(`[data-mode-text="${mode()}"] [lang="${lang}"]`)
    || el.querySelector(`[lang="${lang}"]`) || el).textContent.trim();

  // Attributes can't hold two languages; they are set to the current one.
  // data-i18n="aria-label:settings" sets aria-label to the text "settings".
  function showLanguage() {
    root.lang = language();
    for (const el of document.querySelectorAll('[data-i18n]')) {
      const [attr, key] = el.dataset.i18n.split(':');
      el.setAttribute(attr, textIn(language(), key) + (el.dataset.i18nSuffix || ''));
    }
  }

  // Starred dishes are kept by name. Case and spacing do not matter, and a dish matches by its
  // English or its German name.
  const starKey = (name) => name.toLowerCase().split(/\s+/).filter(Boolean).join(' ');
  const dishKeys = (dish) => [dish.dataset.name, dish.dataset.nameDe].filter(Boolean).map(starKey);
  const isStarred = (dish) => dishKeys(dish).some((k) => settings.star.some((n) => starKey(n) === k));

  // ---------- filtering ----------

  const state = {
    meal: firstMeal(), // "lunch" or "dinner"
    query: '',
  };

  // The meal in the link (the picker keeps it when switching days), otherwise lunch, except
  // after 15:00 today, when dinner is what people are looking for. The server decides the same
  // way; this is for saved pages, which keep the meal of when they were saved.
  function firstMeal() {
    const asked = new URLSearchParams(location.search).get('meal');
    if (asked === 'lunch' || asked === 'dinner') return asked;
    const hasDinner = document.querySelector('.dishes[data-meal="dinner"] .dish') !== null;
    return isToday && hasDinner && zurichClock() >= '15:00' ? 'dinner' : 'lunch';
  }

  // Lowercase and without accents, so "creme" finds "Crème". In the Informatiker mode, which
  // writes ae for ä and _ between the words of a dish's name (see nerdText), "kürbis suppe" and
  // "Kuerbis_Suppe" are the same, whether the page's text was rewritten yet or not.
  const fold = (s) => (mode() ? asciiUmlauts(s).replaceAll('_', ' ') : s)
    .normalize('NFD').replace(/\p{Diacritic}/gu, '').toLowerCase();

  // What the search looks in: each dish's name and description, in both languages. Built here
  // from the page's text rather than sent by the server a second time.
  const bothLanguages = (el) => {
    const spans = el.querySelectorAll('span[lang]');
    return spans.length ? [...spans].map((span) => span.textContent).join(' ') : el.textContent;
  };
  const buildSearchText = () => new Map([...document.querySelectorAll('.dish')].map((dish) => [dish,
    fold(`${bothLanguages(dish.querySelector('.name-text'))} ${bothLanguages(dish.querySelector('.dish-desc'))}`)]));
  let searchText = buildSearchText();

  // No campus selected in the settings means all campuses.
  const campusMatches = (campus) => settings.campuses.length === 0 || settings.campuses.includes(campus);

  function dietMatches(diet) {
    if (settings.diet === 'vegan') return diet === 'vegan';
    if (settings.diet === 'vegetarian') return diet === 'vegan' || diet === 'vegetarian';
    return true;
  }

  const allergenHidden = (dish) => dish.dataset.allergens.split(' ').some((a) => a && settings.hide.includes(a));

  // The budget is a price in CHF for the chosen price group, or not set for no limit.
  // Dishes without a price, or priced per 100g, are always within it.
  const BUDGET_OFF = 15.5; // the slider's right end
  const priceGroup = () => (['staff', 'external'].includes(settings.price) ? settings.price : 'student');
  const hasBudget = () => typeof settings.budget === 'number' && settings.budget < BUDGET_OFF;
  function overBudget(dish) {
    if (!hasBudget() || dish.querySelector('.price small')) return false;
    const price = parseFloat(dish.dataset[priceGroup()]);
    return price > settings.budget;
  }

  // The dishes of a list, without its "Over budget" label.
  const dishesOf = (list) => list.querySelectorAll(':scope > .dish');

  // Current time in Zurich as "HH:MM", whatever the visitor's time zone.
  function zurichClock() {
    return new Intl.DateTimeFormat('en-GB', {
      timeZone: 'Europe/Zurich', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
    }).format(new Date());
  }

  // The date of a time (a Date or milliseconds) in Zurich as "YYYY-MM-DD", like the server's
  // dates and ISO 8601.
  function isoDate(time) {
    const parts = Object.fromEntries(new Intl.DateTimeFormat('en', {
      timeZone: 'Europe/Zurich', year: 'numeric', month: '2-digit', day: '2-digit',
    }).formatToParts(time).map((p) => [p.type, p.value]));
    return `${parts.year}-${parts.month}-${parts.day}`;
  }

  // Today's date in Zurich as "YYYY-MM-DD".
  function zurichDate() {
    return isoDate(new Date());
  }

  // hours looks like "11:15-14:00 17:30-19:30".
  // closingTime is when the current opening window ends ("13:30"), or "" while closed.
  function closingTime(hours) {
    const now = zurichClock();
    for (const window of hours.split(' ')) {
      const [from, to] = window.split('-');
      if (from && now >= from && now < to) return to;
    }
    return '';
  }

  function isOpen(hours) {
    return closingTime(hours) !== '';
  }

  // timeLeft formats the time until a clock time as "1h 20" or "45 min".
  function timeLeft(to) {
    const minutes = (clock) => { const [h, m] = clock.split(':'); return +h * 60 + +m; };
    const left = minutes(to) - minutes(zurichClock());
    return left < 60 ? `${left} min` : `${Math.floor(left / 60)}h ${String(left % 60).padStart(2, '0')}`;
  }

  function notice(id, key, count) {
    const el = document.getElementById(id);
    el.hidden = count === 0;
    setText(el, key, count);
  }

  function apply() {
    const query = fold(state.query.trim());
    const openNow = settings.open === true && isToday;
    let shown = 0;
    let hiddenByAllergens = 0;
    let starredHits = 0;

    for (const card of cards) {
      const campusOk = campusMatches(card.dataset.campus);
      const openOk = !openNow || isOpen(card.dataset.hours);
      const nameHit = query !== '' && fold(card.dataset.name).includes(query);
      let visibleDishes = 0;

      for (const list of card.querySelectorAll('.dishes')) {
        const active = list.dataset.meal === state.meal;
        list.hidden = !active;
        let overShown = false;
        for (const dish of dishesOf(list)) {
          const allergenOk = !allergenHidden(dish);
          if (campusOk && !allergenOk) hiddenByAllergens++;
          if (campusOk && allergenOk && dish.hasAttribute('data-starred')) starredHits++;
          const over = overBudget(dish);
          const ok = allergenOk && dietMatches(dish.dataset.diet) && (!over || settings.overBelow === true)
            && (query === '' || nameHit || searchText.get(dish).includes(query));
          dish.hidden = !ok;
          if (ok && over) overShown = true;
          if (active && ok) visibleDishes++;
        }
        list.querySelector(':scope > .over-budget').hidden = !overShown;
        // No divider above the first shown item or under the off-budget label, also when hidden
        // dishes sit before or between them.
        let previous = null;
        for (const item of list.children) {
          if (item.hidden) continue;
          item.classList.toggle('first-shown', previous === null);
          item.classList.toggle('after-label', previous?.classList.contains('over-budget') === true);
          previous = item;
        }
      }
      for (const span of card.querySelectorAll('[data-for-meal]')) {
        span.hidden = span.dataset.forMeal !== state.meal;
      }

      card.hidden = !(campusOk && openOk && visibleDishes > 0);
      if (!card.hidden) shown++;
    }

    document.getElementById('no-results').hidden = shown > 0 || cards.length === 0;
    notice('hidden-count', 'hiddenDishes', hiddenByAllergens);
    notice('starred-hits', 'starredToday', starredHits);

    for (const button of document.querySelectorAll('[data-meal-button]')) {
      button.setAttribute('aria-pressed', String(button.dataset.mealButton === state.meal));
    }
    placeCards();
  }

  // ---------- open / closed labels, today only, kept current while the page is open ----------

  function refreshStatus() {
    if (!isToday) return;
    if (leavePastDay()) return;
    for (const card of cards) {
      const label = card.querySelector('[data-status]');
      if (!label) continue;
      const closes = closingTime(card.dataset.hours);
      label.hidden = false;
      label.className = `status ${closes ? 'open' : 'closed'}`;
      setText(label, closes ? 'open' : 'closed');
      if (closes) label.append(` · ${mode() ? 'TTL ' : ''}${timeLeft(closes)}`);
    }
    if (settings.open === true) apply();
  }

  // A page showing today can stay open past midnight: phones resume tabs without reloading
  // them, and bring pages back from the back/forward cache. Once its day has passed, go to the
  // current menus. Offline, yesterday's menus beat an error page: wait for the connection.
  function leavePastDay() {
    if (!isToday || body.dataset.date === zurichDate() || offlineNow()) return false;
    location.replace('/');
    return true;
  }
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') leavePastDay();
  });
  window.addEventListener('pageshow', (e) => {
    if (e.persisted) leavePastDay();
  });
  window.addEventListener('online', leavePastDay);

  // ---------- moving things, animated ----------

  // flip runs change(), which reorders elements, and lets each of them glide from its old
  // place to its new one (the "FLIP" technique: First, Last, Invert, Play).
  // A dish is measured relative to its canteen, which may be moving itself.
  // anchor, if given, is what the visitor tapped: the page scrolls with it, so it stays where it
  // was on screen while the rest moves around it.
  function flip(elements, change, anchor) {
    const where = (el) => {
      const r = el.getBoundingClientRect();
      if (!el.closest('.dishes')) return r;
      const card = el.closest('.canteen').getBoundingClientRect();
      return { left: r.left - card.left, top: r.top - card.top };
    };
    const before = new Map(elements.map((el) => [el, where(el)]));
    const anchorTop = anchor?.getBoundingClientRect().top;
    change();
    if (anchor) window.scrollBy({ top: anchor.getBoundingClientRect().top - anchorTop, behavior: 'instant' });
    if (reduceMotion.matches) return;
    for (const [el, old] of before) {
      const now = where(el);
      const dx = old.left - now.left;
      const dy = old.top - now.top;
      if (dx === 0 && dy === 0) continue;
      el.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }], {
        duration: 400, easing: 'cubic-bezier(0.2, 0, 0, 1)',
      });
    }
  }

  // Dishes within the budget first, then the "Over budget" label and the others. In each part
  // starred dishes first, otherwise in the source's order (data-order).
  function sortDishes(list) {
    const order = [...dishesOf(list)].sort((a, b) =>
      (Number(overBudget(a)) - Number(overBudget(b)))
      || (Number(b.hasAttribute('data-starred')) - Number(a.hasAttribute('data-starred')))
      || (a.dataset.order - b.dataset.order));
    const label = list.querySelector(':scope > .over-budget');
    const firstOver = order.findIndex(overBudget);
    if (firstOver < 0) order.push(label);
    else order.splice(firstOver, 0, label);
    list.append(...order);
  }
  const sortAllDishes = () => { for (const list of document.querySelectorAll('.dishes')) sortDishes(list); };

  const isFavourite = (card) => card.querySelector('[data-favourite]').getAttribute('aria-pressed') === 'true';
  const starredCount = (card) => card.querySelectorAll(`.dishes[data-meal="${state.meal}"] .dish[data-starred]`).length;

  // Favourite canteens first, then the others. Sorted by distance, each part has the nearest
  // first. Otherwise favourites with more starred dishes in this meal come before the others,
  // and the rest is in the catalog's order.
  function rankCards() {
    const near = settings.near === true && here;
    return [...cards].sort((a, b) => {
      const fa = isFavourite(a);
      const fb = isFavourite(b);
      if (fa !== fb) return fa ? -1 : 1;
      if (near) return distance(a) - distance(b);
      return (fa ? starredCount(b) - starredCount(a) : 0) || (a.dataset.order - b.dataset.order);
    });
  }

  // On wide screens the canteens are laid out in columns, as many as app.css's --columns says
  // for the window's width, each card going to the shortest one, so there are no gaps under
  // short cards. The layout is only redone when the order, what is shown or the number of
  // columns changes, so opening a dish never makes a canteen jump to another column.
  // The number of columns depends only on the window's width, so it is read again only when
  // that changes: reading it right after the menus changed would make the browser work out
  // the page's styles just for that.
  const columnCount = () => Math.max(1, parseInt(getComputedStyle(grid).getPropertyValue('--columns'), 10) || 1);
  let lastLayout = '';
  let columnsNow = columnCount();
  // The browser lays the page out once, when the cards are measured: they are all put into the
  // first column and measured together, then shared out, rather than measured one at a time,
  // which would make the browser lay the page out again for every card.
  function placeCards() {
    // Hidden (while the page loads or a day switches, see html.loading in app.css), the cards
    // can't be measured: laid out then, they would all land in the first column. They are laid
    // out once shown. The class is checked rather than the grid, as asking the grid whether it
    // shows would make the browser lay out the page right away.
    if (root.classList.contains('loading')) {
      lastLayout = '';
      return;
    }
    const order = rankCards();
    const visibleDishes = (card) => card.querySelectorAll(`.dishes[data-meal="${state.meal}"] > .dish:not([hidden])`).length;
    const layout = `${columnsNow}|${order.map((c) => (c.hidden ? '-' : `${c.dataset.id}:${visibleDishes(c)}`)).join(',')}`;
    if (layout === lastLayout) return;
    lastLayout = layout;
    const focused = document.activeElement; // moving an element takes the focus away
    if (columnsNow === 1) {
      grid.replaceChildren(...order);
    } else {
      const columns = Array.from({ length: columnsNow }, () => Object.assign(document.createElement('div'), { className: 'column' }));
      columns[0].append(...order); // all columns are equally wide, so a card is as tall in any
      grid.replaceChildren(...columns);
      const cardHeights = order.map((card) => (card.hidden ? 0 : card.offsetHeight));
      const heights = columns.map(() => 0);
      order.forEach((card, n) => {
        const i = heights.indexOf(Math.min(...heights));
        if (i > 0) columns[i].append(card);
        heights[i] += cardHeights[n];
      });
    }
    if (focused && focused !== document.activeElement && grid.contains(focused)) focused.focus({ preventScroll: true });
  }
  // Phones resize the window while scrolling (the address bar), so only a change in the number
  // of columns lays the cards out again.
  window.addEventListener('resize', () => {
    const columns = columnCount();
    if (columns === columnsNow) return;
    columnsNow = columns;
    placeCards();
  });
  document.fonts?.ready.then(() => { lastLayout = ''; placeCards(); });

  // markStarred shows the given dishes as starred or not; the button's text follows by CSS.
  function markStarred(dishes) {
    for (const dish of dishes) {
      const on = isStarred(dish);
      dish.toggleAttribute('data-starred', on);
      // Only dishes opened before have the button (see addDetail).
      dish.querySelector('[data-star]')?.setAttribute('aria-pressed', String(on));
    }
  }

  // The list of starred dishes in the settings sheet, each a row that unstars it.
  function showStarredList() {
    const group = document.querySelector('[data-setting="star"]');
    group.querySelectorAll('button').forEach((row) => row.remove());
    for (const name of settings.star) {
      const row = Object.assign(document.createElement('button'), { className: 'choice', type: 'button', value: name });
      const label = Object.assign(document.createElement('span'), { textContent: name });
      label.dataset.dishName = ''; // see nerdText
      row.append(label, Object.assign(document.createElement('span'), { className: 'remove-mark', textContent: '✕' }));
      group.append(row);
    }
    group.querySelector('[data-none]').hidden = settings.star.length > 0;
    showSummaries();
  }

  // The rows that open a list of choices show what is chosen: the names, in both languages,
  // or for starred dishes how many there are.
  function showSummaries() {
    for (const el of document.querySelectorAll('#settings [data-summary]')) {
      const key = el.dataset.summary;
      if (key === 'star') {
        if (settings.star.length > 0) el.textContent = String(settings.star.length);
        else setText(el, 'none');
        continue;
      }
      const chosen = [...document.querySelectorAll(`#settings [data-setting="${key}"] button[aria-pressed="true"]`)];
      if (chosen.length === 0) {
        setText(el, key === 'campuses' ? 'dietAll' : 'none'); // no campus chosen means all
        continue;
      }
      el.replaceChildren(...['en', 'de'].map((lang) => Object.assign(document.createElement('span'), {
        lang, textContent: chosen.map((b) => shownText(b, lang)).join(', '),
      })));
    }
  }

  // name is one of the dish's names; keys are all its names, so unstarring removes the entry
  // whichever language it was starred in. anchor is the dish tapped, if any (see flip).
  function setStarred(name, on, keys = [starKey(name)], anchor = undefined) {
    settings.star = settings.star.filter((n) => !keys.includes(starKey(n)));
    if (on) settings.star.unshift(name);
    saveSettings();
    // Every copy of this dish on the page (it may be served in several canteens) moves.
    const dishes = [...document.querySelectorAll('.dish')].filter((d) => dishKeys(d).some((k) => keys.includes(k)));
    const lists = new Set(dishes.map((d) => d.parentElement));
    flip([...cards, ...[...lists].flatMap((list) => [...list.children])], () => {
      markStarred(dishes);
      for (const list of lists) sortDishes(list);
      apply(); // also moves canteens whose number of starred dishes changed
    }, anchor);
    showStarredList();
  }

  // ---------- sorting canteens by distance ----------
  //
  // The browser is asked for the visitor's location on each visit while the setting is on. It
  // is only used here: never stored, never sent.

  let here = null; // {lat, lng}
  const nearError = document.getElementById('near-error');

  // Metres between the visitor and a canteen (haversine formula).
  function distance(card) {
    const lat = Number(card.dataset.lat);
    const lng = Number(card.dataset.lng);
    if (!here || !lat) return Infinity;
    const rad = Math.PI / 180;
    const a = Math.sin((lat - here.lat) * rad / 2) ** 2
      + Math.cos(here.lat * rad) * Math.cos(lat * rad) * Math.sin((lng - here.lng) * rad / 2) ** 2;
    return 2 * 6371e3 * Math.asin(Math.sqrt(a));
  }

  // "350 m", "1.2 km", "74 km".
  function formatDistance(m) {
    if (m < 1000) return `${Math.round(m / 10) * 10} m`;
    return `${(m / 1000).toFixed(m < 10e3 ? 1 : 0)} km`;
  }

  function showDistances() {
    for (const card of cards) {
      const label = card.querySelector('[data-distance]');
      const m = settings.near === true ? distance(card) : Infinity;
      label.hidden = m === Infinity;
      label.textContent = m === Infinity ? '' : ` · ${formatDistance(m)}`;
    }
  }

  // The canteens glide to their new places.
  function reorderCards() {
    flip(cards, () => {
      showDistances();
      apply();
    });
  }

  function locationFailed() {
    settings.near = false;
    saveSettings();
    here = null;
    showSettingsSheet();
    setText(nearError, 'nearFailed');
    nearError.hidden = false;
    reorderCards();
  }

  function locate() {
    nearError.hidden = true;
    if (settings.near !== true) {
      here = null;
      reorderCards();
      return;
    }
    if (!navigator.geolocation) {
      locationFailed();
      return;
    }
    navigator.geolocation.getCurrentPosition((position) => {
      if (settings.near !== true) return; // turned off meanwhile
      here = { lat: position.coords.latitude, lng: position.coords.longitude };
      reorderCards();
    }, locationFailed, { maximumAge: 5 * 60 * 1000, timeout: 15 * 1000 });
  }

  // ---------- opening a dish ----------
  //
  // Only one dish is open at a time. Opening one closes the open one; both change height
  // smoothly while the page scrolls so the opened dish ends up in the middle of the screen.
  // If the dish has a photo, its large version grows out of the thumbnail.

  const DURATION = 320;
  const ease = (t) => (t < 0.5 ? 4 * t * t * t : 1 - (-2 * t + 2) ** 3 / 2);
  let animating = false;

  // Loads and decodes the large photo; resolves true when it is ready to show, false if it
  // fails or is too slow. Decoding first keeps it from stalling the first frames of the animation.
  function loadPhoto(details, wait) {
    const photo = details.querySelector('.photo');
    if (!photo || !details.querySelector('.thumb')) return Promise.resolve(false);
    photo.src ||= photo.dataset.src;
    return new Promise((resolve) => {
      photo.decode().then(() => resolve(true), () => resolve(false));
      if (wait) setTimeout(() => resolve(false), wait);
    });
  }

  function setExpanded(details, on) {
    details.classList.toggle('expanded', on);
    const photo = details.querySelector('.photo');
    if (photo) photo.hidden = !on;
  }

  // The large photo starts at the thumbnail's place and size and grows into its own.
  // Only the transform is animated, so the browser can run it off the main thread, which is
  // busy changing the dish's height and scrolling (rounded corners would keep it there).
  function growPhoto(details, from) {
    const photo = details.querySelector('.photo');
    if (!photo || !from || reduceMotion.matches) return;
    const to = photo.getBoundingClientRect();
    photo.style.transformOrigin = 'top left';
    photo.animate([
      { transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width}, ${from.height / to.height})` },
      { transform: 'none' },
    ], { duration: DURATION, easing: 'cubic-bezier(0.65, 0, 0.35, 1)' });
  }

  // Where to scroll so that el sits in the middle of the area below the top bar; an element
  // taller than that area starts right below the bar instead. The bar counts only while shown.
  function centredScroll(el) {
    const top = Math.max(0, topbar.getBoundingClientRect().bottom);
    const rect = el.getBoundingClientRect();
    const room = window.innerHeight - top;
    const offset = rect.height > room - 16 ? top + 8 : top + (room - rect.height) / 2;
    const max = document.documentElement.scrollHeight - window.innerHeight;
    return Math.max(0, Math.min(max, window.scrollY + rect.top - offset));
  }

  // Touching or scrolling during the animation hands the scrolling back to the user.
  let userScrolled = false;
  for (const type of ['touchstart', 'wheel']) {
    window.addEventListener(type, () => { userScrolled = true; }, { passive: true });
  }

  // A dish opens once its large photo is ready, so the photo grows out of the thumbnail as the
  // dish opens, waiting at most OPEN_WAIT; meanwhile its thumbnail pulses (see app.css), so the
  // tap shows it was noticed. A photo that takes longer grows in once it is there (growLate).
  // Closing runs the opening backwards: the dish shows its closed row again at once, the large
  // photo shrinks back into the thumbnail and the details fade while the dish shrinks.
  const OPEN_WAIT = 1000;
  const PULSE_AFTER = 150; // a photo that is quicker than this doesn't pulse first

  async function toggleDish(details) {
    if (animating) return;
    animating = true; // also while waiting for the photo: a second tap waits for the first
    const opening = details.open ? null : details;
    const closing = details.open ? details : grid.querySelector('details[open]');
    let photoReady = false;
    if (opening) {
      const row = opening.querySelector('.dish-row');
      const pulse = setTimeout(() => row.classList.add('loading-photo'), PULSE_AFTER);
      photoReady = await loadPhoto(opening, OPEN_WAIT);
      clearTimeout(pulse);
      row.classList.remove('loading-photo');
    }
    const thumbRect = opening?.querySelector('.thumb')?.getBoundingClientRect();
    userScrolled = false;

    const dishes = [opening, closing].filter(Boolean);
    const startHeight = new Map(dishes.map((d) => [d, d.offsetHeight]));
    const anchor = opening?.closest('.dish');
    const scrollStart = window.scrollY;
    const closingExpanded = closing?.classList.contains('expanded');
    const photoRect = closingExpanded ? closing.querySelector('.photo').getBoundingClientRect() : null;
    const detailTop = closing?.querySelector('.dish-detail')?.getBoundingClientRect().top;
    const texts = closingExpanded
      ? [...closing.querySelectorAll('.dish-row > .dish-name, .dish-row > .price, .dish-row > .dish-desc')].map((el) => [el, el.getBoundingClientRect()])
      : [];

    // Lay out the end state, measure it, then go back to the start and animate in between.
    if (closing) {
      closing.open = false;
      setExpanded(closing, false);
    }
    if (opening) {
      addDetail(opening);
      addSummary(opening);
      opening.open = true;
      setExpanded(opening, photoReady);
    }
    const endHeight = new Map(dishes.map((d) => [d, d.offsetHeight]));
    const target = anchor ? Math.round(centredScroll(anchor)) : window.scrollY;

    const finish = () => {
      for (const d of dishes) {
        d.style.height = '';
        d.style.clipPath = '';
      }
      animating = false;
      // A photo that took longer than the wait above grows in when it arrives.
      if (opening && !photoReady) loadPhoto(opening, 0).then((ok) => { if (ok) growLate(opening); });
    };

    if (reduceMotion.matches) {
      window.scrollTo(0, target);
      finish();
      return;
    }

    // Back to the start heights before the closing dish is measured below: with the opening
    // one at its end height, a dish below it would be measured that much lower.
    for (const d of dishes) {
      // Clip only at the top and bottom: the large photo reaches past the dish's sides to
      // the card's edges, and cutting those off would make it jump wider at the end.
      d.style.clipPath = 'inset(0 -20px)';
      d.style.height = `${startHeight.get(d)}px`;
    }
    let fades = [];
    let ghost = null;
    if (closing) {
      // The closing dish shows its closed row at once (the description already cut to two
      // lines, see app.css). Its details stay where they were, below the large photo, and fade
      // out as the dish shrinks over them. The large photo, a copy of it on top, shrinks back
      // into the thumbnail.
      closing.open = true;
      closing.classList.add('closing');
      fades = [...closing.querySelectorAll('.dish-detail')].map((part) => {
        const stay = `translateY(${detailTop - part.getBoundingClientRect().top}px)`;
        return part.animate([{ opacity: 1, transform: stay }, { opacity: 0, transform: stay }], { duration: DURATION * 0.6, fill: 'forwards' });
      });
      if (photoRect) ghost = shrinkPhoto(closing, photoRect);
      // Its name, price and description glide from below the large photo to beside the
      // thumbnail as the photo shrinks, rather than being there at once.
      for (const [el, from] of texts) {
        const to = el.getBoundingClientRect();
        el.animate([{ transform: `translate(${from.left - to.left}px, ${from.top - to.top}px)` }, { transform: 'none' }],
          { duration: DURATION, easing: 'cubic-bezier(0.65, 0, 0.35, 1)' });
      }
    }
    if (opening && photoReady) growPhoto(opening, thumbRect);

    const start = performance.now();
    const step = (now) => {
      const p = Math.min(1, (now - start) / DURATION);
      const e = ease(p);
      for (const d of dishes) {
        d.style.height = `${Math.round(startHeight.get(d) + (endHeight.get(d) - startHeight.get(d)) * e)}px`;
      }
      // Scroll along the same curve as the heights change, so the opened dish glides to the
      // centre. The scroll position is computed, never measured: on iPhones the page reports
      // its position a frame late, and correcting by measurement made the page shake.
      if (anchor && !userScrolled) {
        window.scrollTo(0, Math.round(scrollStart + (target - scrollStart) * e));
      }
      if (p < 1) {
        requestAnimationFrame(step);
        return;
      }
      if (closing) {
        closing.open = false;
        closing.classList.remove('closing');
        closing.style.position = '';
        ghost?.remove();
        for (const fade of fades) fade.cancel();
      }
      finish();
    };
    requestAnimationFrame(step);
  }

  // shrinkPhoto puts a copy of a closing dish's large photo where the photo was (from, measured
  // before the dish showed its closed row) and shrinks it into the thumbnail, fading out at the
  // very end, so the thumbnail takes over. It returns the copy, for toggleDish to remove.
  function shrinkPhoto(details, from) {
    const thumb = details.querySelector('.thumb');
    const photo = details.querySelector('.photo');
    if (!thumb || !photo) return null;
    const box = details.getBoundingClientRect();
    const ghost = photo.cloneNode();
    ghost.hidden = false;
    ghost.removeAttribute('class');
    Object.assign(ghost.style, {
      position: 'absolute', left: `${from.left - box.left}px`, top: `${from.top - box.top}px`,
      width: `${from.width}px`, height: `${from.height}px`, maxWidth: 'none', transformOrigin: 'top left', pointerEvents: 'none',
    });
    details.style.position = 'relative';
    details.append(ghost);
    const to = thumb.getBoundingClientRect();
    const end = `translate(${to.left - from.left}px, ${to.top - from.top}px) scale(${to.width / from.width}, ${to.height / from.height})`;
    ghost.animate([
      { transform: 'none', opacity: 1 },
      { transform: end, opacity: 1, offset: 0.85 },
      { transform: end, opacity: 0 },
    ], { duration: DURATION, easing: 'cubic-bezier(0.65, 0, 0.35, 1)', fill: 'forwards' });
    return ghost;
  }

  // growLate shows a large photo that came after its dish opened: the dish grows to its new
  // height while the photo grows out of the thumbnail, as on opening, instead of the photo
  // popping in. A dish opening or closing meanwhile just gets the photo.
  function growLate(details) {
    if (!details.open) return;
    const from = details.querySelector('.thumb')?.getBoundingClientRect();
    const before = details.offsetHeight;
    setExpanded(details, true);
    if (animating || !from || reduceMotion.matches) return;
    const after = details.offsetHeight;
    animating = true;
    details.style.clipPath = 'inset(0 -20px)';
    growPhoto(details, from);
    details.animate([{ height: `${before}px` }, { height: `${after}px` }], { duration: DURATION, easing: 'cubic-bezier(0.65, 0, 0.35, 1)' })
      .finished.catch(() => {}).finally(() => {
        details.style.clipPath = '';
        animating = false;
      });
  }

  // The large photo starts loading when a closed dish is first touched, not when the touch
  // ends, so it is more often ready when the dish opens. A touch that turns into scrolling
  // cancels the download, so scrolling past dishes doesn't download their photos.
  grid.addEventListener('pointerdown', (e) => {
    const details = e.target.closest('.dish summary')?.parentElement;
    const photo = details?.querySelector('.photo');
    if (!photo || details.open || photo.getAttribute('src')) return;
    photo.src = photo.dataset.src;
    const touch = new AbortController();
    details.addEventListener('pointercancel', () => {
      touch.abort();
      if (!photo.complete && !details.open) photo.removeAttribute('src');
    }, { signal: touch.signal });
    details.addEventListener('pointerup', () => touch.abort(), { signal: touch.signal });
  });

  grid.addEventListener('click', (e) => {
    const summary = e.target.closest('.dish summary');
    if (!summary) return;
    e.preventDefault(); // the browser would open it instantly; toggleDish animates instead
    if (settings.openAll === true) return; // every dish is open already
    toggleDish(summary.parentElement);
  });

  // With the "Expanded dishes" setting on, every dish is open, with its details and its large
  // photo. The photos load lazily, as they come near the screen, rather than all at once; a
  // dish shows its thumbnail until its photo is there, and keeps it if the photo fails.
  function openAll(on) {
    root.toggleAttribute('data-open-all', on);
    for (const details of grid.querySelectorAll('.dish details')) {
      if (on) {
        openFully(details);
        continue;
      }
      details.open = false;
      setExpanded(details, false);
    }
  }

  function openFully(details) {
    addDetail(details);
    addSummary(details);
    details.open = true;
    const photo = details.querySelector('.photo');
    if (!photo || !details.querySelector('.thumb')) return;
    photo.loading = 'lazy';
    photo.src ||= photo.dataset.src;
    if (photo.complete && photo.naturalWidth > 0) {
      setExpanded(details, true);
      return;
    }
    // A hidden image never comes near the screen, so it is shown at once and loads in place;
    // until it has, the thumbnail stays.
    photo.hidden = false;
    photo.addEventListener('load', () => { if (details.open) setExpanded(details, true); }, { once: true });
    photo.addEventListener('error', () => setExpanded(details, false), { once: true });
  }

  // A dish's details (allergens, nutrition, its buttons) are in the page as a <template>, so
  // the browser doesn't build them for every dish up front. They are built the first time the
  // dish opens.
  function addDetail(details) {
    const template = details.querySelector(':scope > template.detail');
    if (!template) return;
    const detail = template.content.cloneNode(true);
    detail.querySelector('[data-star]').setAttribute('aria-pressed', String(details.closest('.dish').hasAttribute('data-starred')));
    template.replaceWith(detail);
  }

  // ---------- nutrition ----------
  //
  // A dish carries its nutrition values per 100 g as numbers (see nutrients in server.go);
  // the labels are in the page once, as <template>s, and are copied in when first shown.

  const NUTRIENTS = ['energy', 'fat', 'saturates', 'carbohydrates', 'sugars', 'fibre', 'protein', 'salt'];
  const KJ_PER_KCAL = 4.184;
  const published = (v) => v !== undefined && v !== '-';

  // The summary: the four values most people look for.
  function addSummary(details) {
    const dish = details.closest('.dish');
    if (!dish.dataset.nutrition || details.querySelector('.macros')) return;
    const summary = document.getElementById('nutrition-summary').content.cloneNode(true);
    const values = dish.dataset.nutrition.split(' ');
    if (dish.dataset.portionG) summary.querySelector('[data-grams]').textContent = `${dish.dataset.portionG} g`;
    else summary.querySelector('[data-portion]').remove();
    for (const item of summary.querySelectorAll('[data-key]')) {
      const v = values[NUTRIENTS.indexOf(item.dataset.key)];
      item.querySelector('b').textContent = !published(v) ? '–' : item.dataset.key === 'energy' ? v : `${Number(v)} g`;
    }
    details.querySelector('.actions').before(summary);
  }

  // The list of all values, added after the dish's buttons the first time it's opened.
  function addNutrition(details) {
    const actions = details.querySelector('.actions');
    let wrap = actions.nextElementSibling;
    if (wrap?.classList.contains('nutrition-wrap')) return wrap;
    wrap = document.getElementById('nutrition-list').content.firstElementChild.cloneNode(true);
    const values = details.closest('.dish').dataset.nutrition.split(' ');
    NUTRIENTS.forEach((key, i) => {
      const row = wrap.querySelector(`[data-key="${key}"]`);
      const v = values[i];
      if (!published(v)) row.remove();
      else row.querySelector('dd').textContent = key === 'energy' ? `${v} kcal · ${Math.round(v * KJ_PER_KCAL)} kJ` : `${Number(v)} g`;
    });
    actions.after(wrap);
    return wrap;
  }

  function toggleNutrition(button) {
    const open = button.getAttribute('aria-expanded') !== 'true';
    button.setAttribute('aria-expanded', String(open));
    const wrap = addNutrition(button.closest('details'));
    wrap.getAnimations().forEach((a) => a.cancel());
    if (reduceMotion.matches) {
      wrap.hidden = !open;
      return;
    }
    wrap.hidden = false;
    const frames = [{ height: '0px', opacity: 0 }, { height: `${wrap.scrollHeight}px`, opacity: 1 }];
    const animation = wrap.animate(open ? frames : frames.reverse(), { duration: DURATION * 0.75, easing: 'ease-in-out' });
    if (!open) animation.onfinish = () => { wrap.hidden = true; };
  }

  // ---------- the day and meal picker ----------

  const whenButton = document.getElementById('when');
  const whenPanel = document.getElementById('when-panel');

  // The button grows into the panel: the panel's outline opens from the button's to its own,
  // while the button's label fades out and the calendar fades in. Closing runs it backwards.
  // The panel then takes the focus itself, not its first button (see openSheet). The promise
  // settles once it is all the way open or closed.
  let morph = [];
  const pickerOpen = () => whenButton.getAttribute('aria-expanded') === 'true';
  function showPicker(open, refocus = false) {
    for (const animation of morph) animation.cancel();
    morph = [];
    whenButton.setAttribute('aria-expanded', String(open));
    if (open) markOfflineDays();
    whenButton.classList.remove('morphed');
    whenPanel.hidden = false;
    const done = () => {
      whenPanel.hidden = !open;
      whenButton.classList.toggle('morphed', open);
      if (open) whenPanel.focus({ preventScroll: true });
      else if (refocus) whenButton.focus();
    };
    if (reduceMotion.matches) {
      done();
      return Promise.resolve();
    }
    const panel = whenPanel.getBoundingClientRect();
    const button = whenButton.getBoundingClientRect();
    const small = `inset(${panel.height - button.height}px 0px 0px ${panel.width - button.width}px round ${button.height / 2}px)`;
    const big = `inset(0px 0px 0px 0px round ${getComputedStyle(whenPanel).borderTopLeftRadius})`;
    const timing = { duration: 340, easing: 'cubic-bezier(0.2, 0, 0, 1)' }; // as slow closing as opening
    const fadeIn = [{ opacity: 0 }, { opacity: 0, offset: 0.3 }, { opacity: 1 }];
    const fadeOut = [{ opacity: 1 }, { opacity: 0, offset: 0.3 }, { opacity: 0 }];
    morph = [
      whenPanel.animate({ clipPath: open ? [small, big] : [big, small] }, timing),
      // Closing, the label comes back once the outline is nearly the button's again.
      whenButton.animate(open ? fadeOut : [{ opacity: 0 }, { opacity: 0, offset: 0.6 }, { opacity: 1 }], timing),
      ...[...whenPanel.children].map((child) => child.animate(open ? fadeIn : fadeOut, timing)),
    ];
    return morph[0].finished.then(done, () => { /* cancelled by the next showPicker */ });
  }

  function showMealLabel() {
    for (const label of document.querySelectorAll('[data-meal-label]')) label.hidden = label.dataset.mealLabel !== state.meal;
  }

  function setMeal(meal) {
    state.meal = meal;
    showMealLabel();
    mealOnLinks();
    apply();
  }

  // Switching day keeps the meal.
  function mealOnLinks() {
    for (const link of document.querySelectorAll('[data-day-link]')) {
      const url = new URL(link.href);
      url.searchParams.set('meal', state.meal);
      link.href = url.pathname + url.search;
    }
  }

  whenButton.addEventListener('click', () => showPicker(!pickerOpen()));
  // Touching or clicking anywhere else, or scrolling the page, closes it too. A press rather than
  // a click: iPhones send no click for a tap on text or empty space.
  document.addEventListener('pointerdown', (e) => {
    if (pickerOpen() && !e.target.closest('.when')) showPicker(false);
  });
  window.addEventListener('scroll', () => {
    if (pickerOpen()) showPicker(false);
  }, { passive: true });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && pickerOpen()) showPicker(false, true);
  });
  // Picking a meal or a day closes the picker.
  for (const button of document.querySelectorAll('[data-meal-button]')) {
    button.addEventListener('click', () => {
      setMeal(button.dataset.mealButton);
      showPicker(false);
    });
  }

  // Picking another day: the picker closes, and the day is switched in place (switchDay). One
  // listener for all days, as switching replaces them.
  whenPanel.addEventListener('click', (e) => {
    const link = e.target.closest('[data-day-link]');
    if (!link || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return; // a new tab
    e.preventDefault();
    pickDay(link);
  });

  function pickDay(link) {
    if (link.classList.contains('unsaved')) return;
    if (link.getAttribute('aria-current') === 'page') {
      if (pickerOpen()) showPicker(false);
      return;
    }
    reachable(link).then((ok) => {
      if (ok) openDay(link);
      else offerDay(link, false);
    });
  }

  function openDay(link) {
    if (pickerOpen()) showPicker(false);
    // The button names the picked day at once, in both languages like the server's both()
    // (lang.go). Should the day not come, the button and the calendar go back.
    const whenDay = document.getElementById('when-day');
    const label = [...whenDay.childNodes];
    const current = document.querySelector('.cal [aria-current="page"]');
    const { shortEn: en, shortDe: de } = link.dataset;
    if (mode()) whenDay.replaceChildren(link.parentElement.dataset.date);
    else whenDay.replaceChildren(...(en === de ? [en] : [['en', en], ['de', de]].map(([lang, text]) =>
      Object.assign(document.createElement('span'), { lang, textContent: text }))));
    current?.removeAttribute('aria-current');
    link.setAttribute('aria-current', 'page');
    switchDay(link.href, true, () => {
      whenDay.replaceChildren(...label);
      link.removeAttribute('aria-current');
      current?.setAttribute('aria-current', 'page');
      offerDay(link, false);
    });
  }

  // ---------- switching days in place ----------
  //
  // Another day replaces the menus on this page rather than loading a new one, so the picker
  // closes smoothly and nothing else on the page moves. The day's page is fetched through
  // sw.js: a saved day comes as soon as the server confirms it is current, mostly within the
  // fade-out (see checkedPage in sw.js), and offline at once. Meanwhile the old menus fade
  // out, and the photos the new day will likely show first start loading (preloadPhotos). As
  // soon as the old menus have faded and the new ones are ready, with their first photos, they
  // fade in, also while the picker is still closing. Only if that takes SKELETON_AFTER longer
  // (new menus coming from the server, a slow connection) do the placeholder cards show in
  // their place, so the screen is never empty for long. The address changes too, so the back
  // button and shared links work as before.
  //
  // If the day doesn't come within SWITCH_WAIT (iPhones in flight mode keep a request waiting
  // instead of failing it), the menus shown stay. A page built for other CSS and JavaScript
  // (after a deploy) is opened the usual way instead.
  //
  // With keep, it is the same day with newer menus (see updateMenus): the visitor stays where
  // they were (see rememberPlace), with the same meal, and no placeholders show, as the menus
  // come from sw.js, which just saved them.

  const SWITCH_WAIT = 8000;
  const FADE_OUT = 200; // the old menus fading
  const SKELETON_AFTER = 150; // then nothing until the placeholders show, if still waiting
  let switching = null; // the switch under way, aborted by the next
  let fading = null; // the old menus' fade-out, which holds them invisible until the new fade in
  const versionOf = (doc) => new URL(doc.querySelector('script[src*="/static/app.js"]')?.src || '/', location.href).searchParams.get('v');

  async function switchDay(href, push, failed = () => {}, keep = false) {
    const place = keep ? rememberPlace() : null;
    switching?.abort();
    const controller = new AbortController();
    switching = controller;
    const current = () => switching === controller;
    const giveUp = setTimeout(() => controller.abort(), SWITCH_WAIT);
    // From where the menus are now: a switch just before may have left them half faded.
    const from = getComputedStyle(grid).opacity;
    fading?.cancel();
    const fade = grid.animate([{ opacity: from }, { opacity: 0 }], { duration: FADE_OUT, fill: 'forwards' });
    fading = fade;
    const faded = new Promise((resolve) => setTimeout(resolve, FADE_OUT));
    const slow = keep ? null : setTimeout(() => {
      root.classList.add('loading', 'waiting');
      window.scrollTo(0, 0);
    }, FADE_OUT + SKELETON_AFTER);
    // A newer switch, or giving up, stops this one's timers.
    controller.signal.addEventListener('abort', () => {
      clearTimeout(giveUp);
      clearTimeout(slow);
    });
    let html = '';
    let url = href;
    try {
      // Offline, sw.js answers with the saved copy without asking the server (see checkedPage).
      const headers = { 'X-Mensaplan-Page': '1', ...(offlineNow() && { 'X-Mensaplan-Offline': '1' }) };
      const response = await fetch(href, { headers, signal: controller.signal });
      if (!response.ok) throw new Error(`status ${response.status}`);
      // Offline, sw.js answers a day it hasn't saved with the first saved one instead; here
      // that counts as the day not coming, so the menus shown stay.
      const asked = new URL(href, location.href).searchParams.get('day');
      if (response.redirected && asked && new URL(response.url).searchParams.get('day') !== asked) throw new Error('not saved');
      url = response.url;
      html = await response.text();
    } catch {
      if (!current()) return; // a newer switch took over
      switching = null;
      clearTimeout(giveUp);
      clearTimeout(slow);
      fade.cancel();
      fading = null;
      root.classList.remove('loading', 'waiting');
      failed();
      return;
    }
    clearTimeout(giveUp);
    if (!current()) return;
    const doc = new DOMParser().parseFromString(html, 'text/html');
    if (versionOf(doc) !== versionOf(document)) {
      clearTimeout(slow);
      location.assign(url);
      return;
    }
    preloadPhotos(doc);
    await faded;
    if (!current()) return;
    if (push) {
      const address = new URL(url);
      history.pushState(null, '', address.pathname + address.search);
    }
    // The new day goes in while the menus are invisible: faded out, or behind the
    // placeholders. Those are taken away for that moment, as hidden, the cards would measure
    // 0px and all land in the first column (see placeCards); nothing is drawn in between.
    const waiting = root.matches('.loading.waiting'); // boot.js may have left "waiting" alone
    root.classList.remove('loading', 'waiting');
    showDay(doc, keep);
    if (place) await restorePlace(place);
    if (!current()) return;
    const photos = firstPhotos();
    if (waiting) root.classList.add('loading', 'waiting');
    if (photos.length) {
      await photosSettled(photos);
      if (!current()) return;
    }
    switching = null;
    clearTimeout(slow);
    root.classList.remove('loading', 'waiting');
    placeCards(); // if anything changed while hidden
    fade.cancel();
    fading = null;
    fadeInMenus();
  }

  // The menus fade in where the placeholders were, without moving, so nothing jumps.
  function fadeInMenus() {
    if (!reduceMotion.matches) grid.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 250, easing: 'ease-out' });
  }

  // preloadPhotos starts loading the photos a new day will likely show first, while the old
  // menus fade out: those of the canteens at the top now (most days have the same canteens),
  // the first few of the meal shown. Which ones really are on the first screen is known once
  // the day is shown (firstPhotos), and by then most of them are there.
  const PRELOAD_CANTEENS = 2; // per column
  const PRELOAD_PHOTOS = 6; // per canteen
  let preloaded = []; // kept, so they aren't thrown away before the day shows
  function preloadPhotos(doc) {
    const ranked = rankCards().filter((card) => !card.hidden).map((card) => card.dataset.id);
    const rank = (card) => (ranked.includes(card.dataset.id) ? ranked.indexOf(card.dataset.id) : ranked.length);
    preloaded = [...doc.querySelectorAll('#canteens > .canteen')]
      .sort((a, b) => rank(a) - rank(b) || a.dataset.order - b.dataset.order)
      .slice(0, columnCount() * PRELOAD_CANTEENS)
      .flatMap((card) => [...card.querySelectorAll(`.dishes[data-meal="${state.meal}"] .thumb`)].slice(0, PRELOAD_PHOTOS))
      .map((thumb) => {
        const img = new Image();
        img.src = thumb.getAttribute('src');
        img.decode().catch(() => { /* failed: dropped once shown, see dropPhoto */ });
        return img;
      });
  }

  // The menus are shown only once the photos on the first screen (and a little below) have
  // loaded, or failed and been removed (see dropPhoto), so no photo pops in or leaves a gap as
  // the visitor looks. firstPhotos needs the menus laid out; photosSettled waits for the
  // photos, at most SETTLE_WAIT (a bit longer than sw.js waits for a photo it hasn't saved).
  const SETTLE_WAIT = 3500;
  function firstPhotos() {
    const below = innerHeight * 1.5;
    return [...grid.querySelectorAll('.thumb')]
      .filter((img) => !img.complete && img.offsetParent && img.getBoundingClientRect().top < below);
  }
  function photosSettled(imgs) {
    const each = imgs.map((img) => new Promise((resolve) => {
      img.addEventListener('load', resolve, { once: true });
      img.addEventListener('error', resolve, { once: true });
      img.loading = 'eager'; // a lazy photo doesn't load while the menus are hidden
      if (img.complete) resolve();
    }));
    return Promise.race([Promise.all(each), new Promise((resolve) => setTimeout(resolve, SETTLE_WAIT))]);
  }

  // showDay puts the day of doc, a page from the server or sw.js, in place of the one shown.
  // With keep, it is newer menus of the same day: the meal shown and the scrolling stay.
  function showDay(doc, keep = false) {
    showPhotos(doc);
    showAroundMenus(doc);
    grid.replaceChildren(...doc.getElementById('canteens').children);
    cards = [...grid.querySelectorAll('.canteen')];
    isToday = body.dataset.date === zurichDate();
    searchText = buildSearchText();
    if (!keep) {
      state.meal = firstMeal();
      showMealLabel();
      if (new URLSearchParams(location.search).has('meal')) mealOnLinks();
    }
    showLanguage(); // the new elements' attributes
    if (!keep) {
      window.scrollTo(0, 0);
      setShift(0);
    }
    lastLayout = ''; // new cards: setUpMenus lays them out (see apply)
    setUpMenus();
    markCalendar();
    showOtherDay();
    if (!checkSaved()) saveDays();
  }

  // showAroundMenus puts in what goes with the day of doc besides its menus: the notes above
  // them, the days in the picker, the day it names and the time of the last refresh.
  function showAroundMenus(doc) {
    // The day, and for a saved copy when it was saved and which days are saved (see sw.js).
    for (const key of ['date', 'saved', 'savedDays']) {
      if (doc.body.dataset[key] === undefined) delete body.dataset[key];
      else body.dataset[key] = doc.body.dataset[key];
    }
    // The server's note ("No menus for Saturday …") and the notes this script wrote for the
    // day before.
    for (const note of document.querySelectorAll('main > p.notice:not([id])')) note.remove();
    offlineNotice.after(...doc.querySelectorAll('main > p.notice:not([id])'));
    // Offline, the notice stays, with the time of the menus now shown.
    if (!body.dataset.saved) shownAt = Date.now();
    if (connection === 'offline') showOffline();
    else offlineNotice.hidden = true;
    const days = document.querySelector('.day-list');
    const newDays = doc.querySelector('.day-list');
    if (days && newDays) replaceAnimated(days, newDays);
    document.getElementById('when-day').replaceWith(doc.getElementById('when-day'));
    document.querySelector('.footer-inner > span').replaceWith(doc.querySelector('.footer-inner > span'));
    dayLinks = [...document.querySelectorAll('[data-day-link]')];
  }

  // replaceAnimated puts to in from's place, going on with from's running animations: the days
  // in the picker, still closing, fade out with the rest instead of showing at once.
  // Its animations are looked up among the picker's own (morph), which is quicker than asking
  // the element.
  function replaceAnimated(from, to) {
    const running = morph.filter((animation) => animation.effect?.target === from && animation.playState === 'running');
    from.replaceWith(to);
    for (const animation of running) {
      const copy = to.animate(animation.effect.getKeyframes(), animation.effect.getTiming());
      copy.currentTime = animation.currentTime;
      const i = morph.indexOf(animation);
      if (i >= 0) morph[i] = copy; // cancelled with the others by the next showPicker
    }
  }

  // Another day than today, while today has menus: "Back to today" shows (see .today-dock in
  // app.css). Checked again for each day and each minute, as today changes at midnight.
  const backToday = document.getElementById('back-today');
  const todayLink = () => dayLinks.find((link) => dayOf(link) === zurichDate());
  function showOtherDay() {
    const other = body.dataset.date !== zurichDate() && todayLink() !== undefined;
    root.toggleAttribute('data-other-day', other);
    backToday.tabIndex = other ? 0 : -1;
  }
  backToday.addEventListener('click', () => {
    const link = todayLink();
    if (link) pickDay(link);
  });

  // Back and forward go through the days switched to, the same way.
  history.scrollRestoration = 'manual';
  window.addEventListener('popstate', () => switchDay(location.href, false));

  // ---------- the top bar ----------
  //
  // The bar follows the page: scrolling down pushes it up and out of the screen by as much as
  // the page moves, scrolling up pulls it back in the same way. Where the scrolling stops, it
  // stays, partly out if need be. It is all the way in at the top of the page and while the
  // search has the keyboard, and keeps still while a dish opens (that scrolls the page itself).

  const clampedY = () => {
    // The bounce past either end on iPhones scrolls too; it counts as being at that end.
    const max = document.documentElement.scrollHeight - window.innerHeight;
    return Math.min(Math.max(window.scrollY, 0), Math.max(max, 0));
  };
  let lastY = clampedY();
  let shift = 0; // how far the bar is pushed up, from 0 to its height

  // Moves the bar, and tells what sticks under it how much of the window's top it still
  // covers (--bar-offset, see app.css). Whole pixels, so its edge and what sticks under it
  // meet without a gap.
  //
  // The bar's height is kept in barHeight, updated whenever it changes, rather than measured
  // each time: measuring right after the menus changed (a day switched in) would make the
  // browser lay out the page just for that.
  let barHeight = topbar.offsetHeight;
  function setShift(px) {
    shift = px; // exact, so slow scrolling adds up
    const drawn = Math.round(px);
    topbar.style.transform = drawn > 0 ? `translateY(${-drawn}px)` : '';
    root.style.setProperty('--bar-offset', `${barHeight - drawn}px`);
  }

  window.addEventListener('scroll', () => {
    const y = clampedY();
    const dy = y - lastY;
    lastY = y;
    if (animating) return;
    if (document.activeElement === searchInput) {
      setShift(0);
      return;
    }
    // Never further out than the page has scrolled, so it is all the way in at the top.
    const h = barHeight;
    setShift(Math.min(Math.max(shift + dy, 0), h, y));
  }, { passive: true });

  new ResizeObserver(([entry]) => {
    barHeight = Math.round(entry.borderBoxSize?.[0]?.blockSize ?? topbar.offsetHeight);
    setShift(Math.min(shift, barHeight));
  }).observe(topbar, { box: 'border-box' }); // its whole height, padding included

  // The day picker shows today with a dot and the days before it greyed out, by the visitor's
  // clock, so a page saved days ago still shows them right.
  function markCalendar() {
    const today = zurichDate();
    for (const cell of document.querySelectorAll('.cal td[data-date]')) {
      cell.classList.toggle('today', cell.dataset.date === today);
      cell.classList.toggle('past', cell.dataset.date < today);
    }
  }

  // ---------- favourites and stars ----------

  const searchInput = document.getElementById('search');
  searchInput.addEventListener('input', (e) => {
    state.query = e.target.value;
    apply();
  });

  // Favourite canteens and starred dishes are saved right away and move into place.
  grid.addEventListener('click', (e) => {
    const favourite = e.target.closest('[data-favourite]');
    if (favourite) {
      const id = favourite.closest('.canteen').dataset.id;
      const on = favourite.getAttribute('aria-pressed') !== 'true';
      favourite.setAttribute('aria-pressed', String(on));
      settings.fav = settings.fav.filter((x) => x !== id);
      if (on) settings.fav.push(id);
      saveSettings();
      flip(cards, placeCards, favourite.closest('.canteen'));
      return;
    }
    const nutrition = e.target.closest('[data-nutrition-toggle]');
    if (nutrition) {
      toggleNutrition(nutrition);
      return;
    }
    const star = e.target.closest('[data-star]');
    if (star) {
      const dish = star.closest('.dish');
      const name = language() === 'de' ? dish.dataset.nameDe || dish.dataset.name : dish.dataset.name;
      setStarred(name, star.getAttribute('aria-pressed') !== 'true', dishKeys(dish), dish);
    }
  });

  // ---------- the settings sheet ----------
  //
  // Every setting takes effect immediately and is saved in this browser.

  const dialog = document.getElementById('settings');
  const sheetIsCentred = window.matchMedia('(min-width: 700px)'); // see dialog.sheet in app.css

  // On phones a sheet slides up from the bottom; on wide screens it fades and grows in the
  // middle. Closing plays the same backwards, from pulledBy pixels lower when the visitor
  // pulled the sheet down to close it.
  function animateSheet(sheet, opening, pulledBy = 0) {
    const hidden = sheetIsCentred.matches
      ? { opacity: 0, transform: 'scale(0.96)' }
      : { transform: 'translateY(100%)' };
    const shown = sheetIsCentred.matches ? { opacity: 1, transform: 'none' }
      : { transform: pulledBy ? `translateY(${pulledBy}px)` : 'none' };
    const options = { duration: opening ? 280 : 200, easing: opening ? 'cubic-bezier(0.2, 0, 0, 1)' : 'cubic-bezier(0.4, 0, 1, 1)', fill: 'forwards' };
    const frames = opening ? [hidden, shown] : [shown, hidden];
    const fade = opening ? [{ opacity: 0 }, { opacity: 1 }] : [{ opacity: 1 }, { opacity: 0 }];
    const animations = [
      sheet.animate(frames, options),
      sheet.animate(fade, { ...options, pseudoElement: '::backdrop' }),
    ];
    // Resolves when both are done, then removes them so they don't hold their end state.
    return Promise.all(animations.map((a) => a.finished)).then(() => animations);
  }

  // The sheet itself takes the focus (see autofocus in page.html), not its first button: on
  // iPhones that button would show the focus ring as if it had been chosen.
  function openSheet(sheet) {
    sheet.showModal();
    if (document.activeElement !== sheet) sheet.focus({ preventScroll: true });
    if (reduceMotion.matches) return;
    animateSheet(sheet, true).then((animations) => animations.forEach((a) => a.cancel()));
  }

  const closingSheets = new Set();
  async function closeSheet(sheet, pulledBy = 0) {
    if (closingSheets.has(sheet) || !sheet.open) return;
    closingSheets.add(sheet);
    const animations = reduceMotion.matches ? [] : await animateSheet(sheet, false, pulledBy);
    sheet.close();
    sheet.style.transform = '';
    animations.forEach((a) => a.cancel());
    closingSheets.delete(sheet);
  }

  // A sheet's close button, Escape and a tap outside it (on the dimmed page, which the browser
  // reports as a tap on the sheet itself) close it with the same animation. The tap has to
  // start outside too, so a drag from inside the sheet that ends outside doesn't close it.
  function closesSheet(sheet, button) {
    button.addEventListener('click', () => closeSheet(sheet));
    sheet.addEventListener('cancel', (e) => {
      e.preventDefault();
      closeSheet(sheet);
    });
    const outside = (e) => {
      if (e.target !== sheet) return false;
      const box = sheet.getBoundingClientRect();
      return e.clientX < box.left || e.clientX > box.right || e.clientY < box.top || e.clientY > box.bottom;
    };
    let startedOutside = false;
    sheet.addEventListener('pointerdown', (e) => { startedOutside = outside(e); });
    sheet.addEventListener('click', (e) => {
      if (startedOutside && outside(e)) closeSheet(sheet);
      startedOutside = false;
    });
  }

  // On phones a sheet also closes when pulled down from its top, like the system's own sheets.
  // A pull that starts upwards scrolls the sheet as usual; a short slow pull springs back.
  const PULL_START = 8;
  function swipeCloses(sheet) {
    let startY = null;
    let startTime = 0;
    let pulled = 0;
    sheet.addEventListener('touchstart', (e) => {
      startY = null;
      if (sheetIsCentred.matches || e.touches.length !== 1 || sheet.scrollTop > 0) return;
      if (e.target.closest('input, select, textarea')) return;
      startY = e.touches[0].clientY;
      startTime = e.timeStamp;
      pulled = 0;
    }, { passive: true });
    sheet.addEventListener('touchmove', (e) => {
      if (startY === null) return;
      const dy = e.touches[0].clientY - startY;
      if (pulled === 0 && dy < 0) {
        startY = null;
        return;
      }
      // A tap's jitter is not a pull: the first PULL_START pixels pass as a tap.
      if (pulled === 0 && dy < PULL_START) return;
      e.preventDefault(); // instead of the sheet's own bounce
      pulled = Math.max(0, dy);
      sheet.style.transform = `translateY(${pulled}px)`;
    }, { passive: false });
    const end = (e) => {
      if (startY === null) return;
      startY = null;
      if (pulled === 0) return;
      const fast = pulled / Math.max(1, e.timeStamp - startTime) > 0.5; // px per ms
      if (pulled > 120 || (pulled > 40 && fast)) {
        closeSheet(sheet, pulled);
      } else {
        sheet.style.transform = '';
        if (!reduceMotion.matches) {
          sheet.animate([{ transform: `translateY(${pulled}px)` }, { transform: 'none' }], { duration: 200, easing: 'cubic-bezier(0.2, 0, 0, 1)' });
        }
      }
      pulled = 0;
    };
    sheet.addEventListener('touchend', end);
    sheet.addEventListener('touchcancel', end);
  }

  document.getElementById('open-settings').addEventListener('click', () => {
    openSheet(dialog);
    fitControls();
  });
  closesSheet(dialog, document.getElementById('close-settings'));
  for (const button of dialog.querySelectorAll('.sheet-close:not(#close-settings)')) {
    button.addEventListener('click', () => closeSheet(dialog));
  }
  swipeCloses(dialog);

  // The sheet's pages: a row opens its list of choices, the back button (or Escape) returns
  // to the main page where it was left. The sheet keeps its height meanwhile, so a short list
  // doesn't make it jump.
  const mainPage = dialog.querySelector('.sheet-page[data-page="main"]');
  let mainScroll = 0;
  let openedFrom = null;
  function showPage(name, from = null) {
    const page = dialog.querySelector(`.sheet-page[data-page="${name}"]`);
    const leaving = dialog.querySelector('.sheet-page:not([hidden])');
    if (!page || page === leaving) return;
    if (page !== mainPage) {
      mainScroll = dialog.scrollTop;
      openedFrom = from;
      dialog.style.minHeight = `${dialog.offsetHeight}px`;
    }
    leaving.hidden = true;
    page.hidden = false;
    if (page === mainPage) {
      dialog.style.minHeight = '';
      fitControls();
      dialog.scrollTop = mainScroll;
      openedFrom?.focus({ preventScroll: true });
    } else {
      dialog.scrollTop = 0;
      page.querySelector('.sheet-back').focus({ preventScroll: true });
    }
    if (!reduceMotion.matches) {
      const from = page === mainPage ? -24 : 24;
      page.animate([{ transform: `translateX(${from}px)`, opacity: 0 }, { transform: 'none', opacity: 1 }],
        { duration: 220, easing: 'cubic-bezier(0.2, 0, 0, 1)' });
    }
  }
  dialog.addEventListener('click', (e) => {
    const row = e.target.closest('[data-open-page]');
    if (row) showPage(row.dataset.openPage, row);
    else if (e.target.closest('.sheet-back')) showPage('main');
  });
  // Runs before closesSheet's listener: a capturing listener on the target itself comes first.
  dialog.addEventListener('cancel', (e) => {
    if (!mainPage.hidden) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    showPage('main');
  }, { capture: true });
  // The sheet opens on its main page again.
  dialog.addEventListener('close', () => {
    if (!mainPage.hidden) return;
    for (const page of dialog.querySelectorAll('.sheet-page')) page.hidden = page !== mainPage;
    dialog.style.minHeight = '';
    dialog.scrollTop = mainScroll;
  });

  function showPrices(dishes = document.querySelectorAll('.dish')) {
    const group = priceGroup();
    for (const dish of dishes) {
      dish.querySelector('.price-value').textContent = dish.dataset[group];
    }
  }

  // ---------- the budget ----------

  const budgetSlider = document.getElementById('budget');
  const budgetValue = document.getElementById('budget-value');
  const overBelow = document.getElementById('over-below');

  // Shows the budget in the sheet: the slider, its value and the tick box.
  function showBudget() {
    budgetSlider.value = hasBudget() ? settings.budget : BUDGET_OFF;
    if (hasBudget()) budgetValue.textContent = `CHF ${settings.budget.toFixed(2)}`;
    else setText(budgetValue, 'noLimit');
    budgetSlider.setAttribute('aria-valuetext', hasBudget() ? budgetValue.textContent : textIn(language(), 'noLimit'));
    overBelow.checked = settings.overBelow === true;
    overBelow.disabled = !hasBudget();
  }

  // The dishes move between the two parts of each list as the budget or price group changes.
  function applyBudget() {
    sortAllDishes();
    apply();
  }

  budgetSlider.addEventListener('input', () => {
    const value = Number(budgetSlider.value);
    if (value >= BUDGET_OFF) delete settings.budget;
    else settings.budget = value;
    showBudget();
    applyBudget();
  });
  budgetSlider.addEventListener('change', saveSettings);
  overBelow.addEventListener('change', () => {
    settings.overBelow = overBelow.checked;
    saveSettings();
    apply();
  });

  function showTheme() {
    const root = document.documentElement;
    if (settings.theme === 'light' || settings.theme === 'dark') root.dataset.theme = settings.theme;
    else delete root.dataset.theme;
  }

  const applySetting = {
    price: () => { showPrices(); applyBudget(); },
    theme: showTheme,
    lang: () => { showLanguage(); showBudget(); labelSelects(); fitControls(); },
    near: locate,
    search: showSearch,
    noFooter: () => root.toggleAttribute('data-no-footer', settings.noFooter === true),
    openAll: () => { openAll(settings.openAll === true); lastLayout = ''; placeCards(); },
  };

  // The search bar shows only when turned on; turning it off also ends a search.
  function showSearch() {
    root.toggleAttribute('data-search', settings.search === true);
    if (settings.search !== true && state.query !== '') {
      searchInput.value = '';
      state.query = '';
    }
    apply();
  }

  // Whether an on/off setting is on. Most are off until turned on; one marked
  // data-default="on" (the usage reports) is on until turned off.
  const switchOn = (group) => (group.dataset.default === 'on'
    ? settings[group.dataset.setting] !== false
    : settings[group.dataset.setting] === true);

  // Shows the saved settings in the sheet's buttons.
  function showSettingsSheet() {
    for (const group of dialog.querySelectorAll('[data-setting]')) {
      const key = group.dataset.setting;
      if (key === 'star') continue;
      if (group.matches('.switch')) {
        group.setAttribute('aria-checked', String(switchOn(group)));
        continue;
      }
      let value = key === 'lang' ? language() : settings[key];
      if (key === 'price' && !['staff', 'external'].includes(value)) value = 'student';
      if (key === 'diet' && !['vegetarian', 'vegan'].includes(value)) value = '';
      if (key === 'theme' && !['light', 'dark'].includes(value)) value = 'system';
      for (const b of group.querySelectorAll('button')) {
        b.setAttribute('aria-pressed', String(Array.isArray(value) ? value.includes(b.value) : b.value === value));
      }
    }
    showStarredList();
    showBudget();
    syncSelects();
  }

  for (const group of dialog.querySelectorAll('[data-setting]')) {
    const key = group.dataset.setting;
    group.addEventListener('click', (e) => {
      const button = e.target.closest('button');
      if (!button) return;
      if (group.matches('.switch')) {
        // An on/off setting.
        settings[key] = !switchOn(group);
        group.setAttribute('aria-checked', String(settings[key]));
        saveSettings();
        (applySetting[key] || apply)();
        return;
      }
      if (key === 'star') {
        // Unstarring from the list of starred dishes.
        button.remove();
        setStarred(button.value, false);
        return;
      }
      if (Array.isArray(settings[key])) {
        // Several values: campuses, hidden allergens.
        const on = button.getAttribute('aria-pressed') !== 'true';
        button.setAttribute('aria-pressed', String(on));
        settings[key] = settings[key].filter((v) => v !== button.value);
        if (on) settings[key].push(button.value);
        showSummaries();
      } else {
        // One value: price, diet, language, theme.
        for (const b of group.querySelectorAll('button')) b.setAttribute('aria-pressed', String(b === button));
        settings[key] = button.value;
      }
      saveSettings();
      syncSelects();
      // The new language changes the length of the texts above the language setting; it
      // stays where it is, under the visitor's finger.
      if (key === 'lang') keepInPlace(document.getElementById('lang-setting'), applySetting.lang);
      else (applySetting[key] || apply)();
    });
  }

  // Runs change() and scrolls the sheet so that el stays where it was on screen.
  function keepInPlace(el, change) {
    const before = el.getBoundingClientRect().top;
    change();
    dialog.scrollTop += el.getBoundingClientRect().top - before;
  }

  // ---------- single choices as dropdowns where the buttons don't fit ----------
  //
  // A heading and its single-choice buttons share a line. Each row of buttons gets a dropdown
  // twin, shown instead where heading and buttons don't fit next to each other (in a narrow
  // window, or in the longer German texts). Choosing in the dropdown presses the matching
  // button, so both always agree.

  const visibleText = (el) => shownText(el, language());
  const selects = [...dialog.querySelectorAll('.setting-head > .segmented[data-setting]')].map((group) => {
    const select = document.createElement('select');
    for (const button of group.querySelectorAll('button')) select.append(new Option('', button.value));
    select.addEventListener('change', () => group.querySelector(`button[value="${CSS.escape(select.value)}"]`)?.click());
    const wrap = Object.assign(document.createElement('span'), { className: 'select-wrap' });
    wrap.append(select);
    group.after(wrap);
    return { group, select, head: group.closest('.setting-head') };
  });

  // The dropdowns' texts, in the page's language (an <option> can't hold both).
  function labelSelects() {
    for (const { group, select, head } of selects) {
      select.setAttribute('aria-label', visibleText(head.querySelector('h4')));
      [...group.querySelectorAll('button')].forEach((button, i) => { select.options[i].textContent = visibleText(button); });
    }
  }

  function syncSelects() {
    for (const { group, select } of selects) {
      const pressed = group.querySelector('button[aria-pressed="true"]');
      if (pressed) select.value = pressed.value;
    }
  }

  // Measured with every row's buttons in place: a line whose content is wider than the line
  // shows its dropdown. All lines are reset first and measured together, so the page is laid
  // out once.
  function fitControls() {
    if (!dialog.open) return;
    for (const { head } of selects) head.classList.remove('compact');
    const tooWide = selects.map(({ head }) => head.scrollWidth > head.clientWidth);
    selects.forEach(({ head }, i) => head.classList.toggle('compact', tooWide[i]));
  }
  new ResizeObserver(fitControls).observe(dialog);

  // A photo that cannot be loaded (or turned out to be a logo) is removed, so the dish row
  // looks like one without a photo instead of showing an empty square.
  function dropPhoto(img) {
    const row = img.closest('.dish-row');
    row?.classList.remove('has-photo');
    row?.querySelector('.photo')?.remove();
    img.remove();
  }
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!(img instanceof HTMLImageElement)) return;
    // A photo drawn as ASCII art that can't be had (offline, say): the photo itself instead.
    if (img.dataset.photoSrc && img.getAttribute('src') !== img.dataset.photoSrc) {
      img.dataset.noAscii = '';
      showPhotos(img.parentElement);
      return;
    }
    if (img.classList.contains('thumb')) dropPhoto(img);
  }, true);

  // ---------- modes ----------

  // In a mode, the dish photos show as ASCII art the server draws from them (see ASCIISuffix in
  // photos.go): /photos/<key>-ascii1.png in place of /photos/<key>.jpg, and
  // /photos/<key>-ascii1-large.png in place of /photos/<key>-large3.jpg. Each photo keeps its
  // own address in data-photo-src, to go back to it.
  const ASCII_SUFFIX = '-ascii1';
  const asciiURL = (url) => url.replace(/\/photos\/([0-9a-f]+)(-large\d*)?\.jpg$/,
    (_, key, large) => `/photos/${key}${ASCII_SUFFIX}${large ? '-large' : ''}.png`);

  // showPhotos shows the photos within an element or document as the page's mode wants them.
  // The thumbnail's address is its src, the large photo's its data-src until it is first shown.
  function showPhotos(within = document) {
    for (const img of within.querySelectorAll('img.thumb, img.photo')) {
      const attr = img.classList.contains('thumb') ? 'src' : 'data-src';
      img.dataset.photoSrc ||= img.getAttribute(attr);
      const url = mode() && img.dataset.noAscii === undefined ? asciiURL(img.dataset.photoSrc) : img.dataset.photoSrc;
      if (img.getAttribute(attr) !== url) img.setAttribute(attr, url);
      if (attr === 'data-src' && img.getAttribute('src') && img.getAttribute('src') !== url) img.src = url;
    }
  }

  // setMode turns a mode on, or with '' off, and saves it. The texts change at once (see
  // setText and nerdText), the photos as their drawings arrive. Turning it off loads the page
  // again, the simplest way to have every text back as it was.
  function setMode(next) {
    const was = mode();
    if (MODES.includes(next)) settings.mode = next;
    else delete settings.mode;
    saveSettings();
    if (was && !mode()) {
      location.reload();
      return;
    }
    if (mode()) root.dataset.mode = mode();
    else delete root.dataset.mode;
    showLanguage();
    showSummaries();
    showBudget();
    labelSelects();
    fitControls();
    showPhotos();
    refreshStatus();
    if (mode() === 'informatiker') nerdText();
  }

  // In the Informatiker mode, every text on the page has ae, oe and ue for its umlauts, and the
  // names of dishes (.name-text, and [data-dish-name] in the settings) _ for their spaces. The
  // texts are rewritten where they are, and so are those added or changed later, as they come
  // (a new day, the open label every minute).
  function nerdNode(node) {
    const parent = node.parentElement;
    if (!parent || parent.closest('script, style')) return;
    let text = asciiUmlauts(node.data);
    if (parent.closest('.name-text, [data-dish-name]')) text = text.replace(/\s+/g, '_');
    if (text !== node.data) node.data = text; // a change seen again below changes nothing
  }
  function nerdTree(el) {
    if (el.nodeType === Node.TEXT_NODE) {
      nerdNode(el);
      return;
    }
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    while (walker.nextNode()) nerdNode(walker.currentNode);
  }
  let nerdObserver = null;
  function nerdText() {
    if (nerdObserver) return;
    nerdTree(document.body);
    nerdObserver = new MutationObserver((records) => {
      for (const record of records) {
        if (record.type === 'characterData') nerdNode(record.target);
        else for (const node of record.addedNodes) nerdTree(node);
      }
    });
    nerdObserver.observe(document.body, { subtree: true, childList: true, characterData: true });
  }

  // The way in: three taps (or clicks) in a row on the label of a canteen open for exactly 42
  // more minutes ("Open · 42 min", as the label shows it) ask whether the visitor studies
  // computer science; "Yes" turns the mode on.
  const question = document.getElementById('cs-question');
  const TAPS = 3;
  const TAP_GAP = 500; // ms at most between two taps
  let taps = { label: null, count: 0, at: 0 };
  grid.addEventListener('pointerup', (e) => {
    if (e.button !== 0 || mode()) return;
    const label = e.target.closest('.status.open');
    if (!label || !isToday || !label.textContent.endsWith(' · 42 min')) return;
    const now = e.timeStamp;
    taps = taps.label === label && now - taps.at < TAP_GAP
      ? { label, count: taps.count + 1, at: now }
      : { label, count: 1, at: now };
    if (taps.count < TAPS) return;
    taps = { label: null, count: 0, at: 0 };
    window.getSelection()?.removeAllRanges(); // a triple click selects the line
    askInformatiker();
  });
  function askInformatiker() {
    openSheet(question);
  }
  closesSheet(question, document.getElementById('cs-no'));
  swipeCloses(question);
  document.getElementById('cs-yes').addEventListener('click', async () => {
    await closeSheet(question);
    setMode('informatiker');
  });
  // In the mode, its switch in the settings, on: switching it off leaves the mode.
  document.getElementById('mode-switch').addEventListener('click', (e) => {
    e.currentTarget.setAttribute('aria-checked', 'false');
    setMode('');
  });

  // ---------- The Konami code in the Informatiker mode: Matrix rain ----------
  // ↑ ↑ ↓ ↓ ← → ← → B A, typed while the mode is on (it doesn't turn the mode on), lets green
  // words rain down the page for a few seconds: the names of the day's dishes, and one term of
  // a computer science course to about three of them.

  const KONAMI = ['ArrowUp', 'ArrowUp', 'ArrowDown', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'ArrowLeft', 'ArrowRight', 'b', 'a'];
  const CS_TERMS = ['modus_ponens', 'induction', 'equivalence_relation', 'bijection', 'pigeonhole_principle', 'RSA',
    'group', 'abelian_group', 'cyclic_group', 'monoid', 'ring', 'field', 'polynomial_ring', 'finite_field', 'GF(p)',
    'irreducible_polynomial', 'integral_domain', 'homomorphism', 'isomorphism', 'lagranges_theorem', 'eigenvalue',
    'gaussian_elimination', 'CR_decomposition', 'spectral_theorem', 'null_space', 'column_space', 'span', 'determinant',
    'orthogonal_projection', 'gram_schmidt', 'least_squares', 'SVD', 'O(n_log_n)', 'mergesort', 'quicksort', 'heap',
    'AVL_tree', 'dijkstra', 'dynamic_programming', 'invariant', 'master_theorem', 'NullPointerException',
    'StackOverflowError', 'recursion', 'precondition', 'postcondition', 'hoare_triple', 'EBNF'];
  const RAIN_MS = 6000;
  let konami = 0;

  document.addEventListener('keydown', (e) => {
    if (mode() !== 'informatiker' || e.target.closest?.('input, textarea, select, [contenteditable]')) {
      konami = 0;
      return;
    }
    const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
    konami = key === KONAMI[konami] ? konami + 1 : (key === KONAMI[0] ? 1 : 0);
    if (konami === KONAMI.length) {
      konami = 0;
      matrixRain();
    }
  });

  const shuffled = (list) => {
    const a = [...list];
    for (let i = a.length - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1));
      [a[i], a[j]] = [a[j], a[i]];
    }
    return a;
  };

  // rainWords are the words to rain: the day's dishes in random order, with _ for their spaces,
  // and after every third a term.
  function rainWords() {
    const dishes = [...new Set([...document.querySelectorAll('.dish .name-text')]
      .map((el) => asciiUmlauts(shownText(el, language())).replace(/\s+/g, '_')).filter(Boolean))];
    const terms = shuffled(CS_TERMS);
    const words = [];
    shuffled(dishes).forEach((dish, i) => {
      words.push(dish);
      if (i % 3 === 2) words.push(terms[(i / 3 | 0) % terms.length]);
    });
    return words.length ? words : terms;
  }

  function matrixRain() {
    if (document.getElementById('matrix-rain')) return;
    const canvas = Object.assign(document.createElement('canvas'), { id: 'matrix-rain' });
    canvas.setAttribute('aria-hidden', 'true');
    document.body.append(canvas);
    const ctx = canvas.getContext('2d');
    const scale = devicePixelRatio || 1;
    const width = innerWidth;
    const height = innerHeight;
    canvas.width = width * scale;
    canvas.height = height * scale;
    ctx.scale(scale, scale);
    const size = 15;
    const line = size * 1.15;
    const styles = getComputedStyle(root);
    const green = styles.getPropertyValue('--green-mark').trim();
    const head = root.dataset.theme === 'dark' || (root.dataset.theme !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches)
      ? '#d8ffe9' : styles.getPropertyValue('--diet-vegan').trim();
    ctx.font = `600 ${size}px ${styles.getPropertyValue('--font-mono')}`;
    ctx.textBaseline = 'top';

    const words = rainWords();
    let next = 0;
    // A drop is a word falling down a column, its last letter ahead; it starts after delay ms.
    const drop = (x, delay) => ({
      x, word: [...words[next++ % words.length]], delay, y: -line, speed: 0.12 + Math.random() * 0.16,
    });
    const columns = Math.floor(width / (size * 1.25));
    const drops = Array.from({ length: columns }, (_, i) => drop(i * size * 1.25 + 4, Math.random() * 1800));
    const still = matchMedia('(prefers-reduced-motion: reduce)').matches;

    let start;
    function frame(now) {
      start ??= now;
      const t = still ? 2500 : now - start;
      ctx.clearRect(0, 0, width, height);
      for (const d of drops) {
        if (t < d.delay) continue;
        const y = (t - d.delay) * d.speed;
        // The word's letters stand above its head, fading upwards.
        d.word.forEach((c, i) => {
          const from = d.word.length - 1 - i;
          const cy = y - from * line;
          if (cy < -line || cy > height) return;
          ctx.globalAlpha = i === d.word.length - 1 ? 1 : Math.max(0.15, 1 - from / (d.word.length + 2));
          ctx.fillStyle = i === d.word.length - 1 ? head : green;
          ctx.fillText(c, d.x, cy);
        });
        // Once its last letter is gone below the page, the column takes the next word.
        if (!still && y - d.word.length * line > height && t < RAIN_MS - 1500) {
          Object.assign(d, drop(d.x, t + Math.random() * 400));
        }
      }
      ctx.globalAlpha = 1;
      if (!still && t < RAIN_MS) requestAnimationFrame(frame);
      else setTimeout(() => {
        canvas.classList.add('gone');
        setTimeout(() => canvas.remove(), 700);
      }, still ? 2500 : 0);
    }
    requestAnimationFrame(frame);
  }
  // Photos that already failed before this script ran.
  for (const img of document.querySelectorAll('.thumb')) {
    if (img.complete && img.naturalWidth === 0) dropPhoto(img);
  }

  // ---------- saved pages and offline ----------
  //
  // While online, sw.js is told every day the picker offers and saves them (again only when
  // their menus changed). Opening the site, it shows a saved page once the server confirmed it
  // is current, or else the new page (see openedPage in sw.js). When the server takes too long
  // for that, it shows the saved page, marked with data-saved (the time it was saved) and
  // data-saved-days, to be checked here. Until the server answers, the
  // visitor counts as offline: the picker offers only the saved days, so no tap leads to a day
  // that can't be shown. The notice saying so waits OFFLINE_AFTER, so it doesn't flash when the
  // answer comes quickly, unless the device says it is offline or the request fails.
  // checkSaved asks sw.js whether the page is current (see refreshPage in sw.js); once the
  // server answered:
  //   - the notice goes (if shown) and every day is back,
  //   - if the menus changed, what changed shows where the visitor is (see updateMenus; sw.js
  //     saved them meanwhile): the dishes and canteens that changed fade in anew, the rest stays
  //     as it is, and so does the dish they opened,
  //   - if only the site changed (a deploy), the page stays as it is: loading it again would
  //     flash just as it opened. sw.js saved the new version, which opens on the next start.
  // Without an answer it asks again as soon as the connection is back (see the connection). A
  // saved day switched to in place is checked by sw.js before it comes (see checkedPage), so it
  // isn't marked.

  const OFFLINE_AFTER = 1000;
  const dayOf = (link) => new URL(link.href).searchParams.get('day');
  let dayLinks = [...document.querySelectorAll('[data-day-link]')];
  const offlineNotice = document.getElementById('offline');
  let shownAt = Date.now(); // when the menus shown last came from the server (see showOffline)
  let recheck = null; // checkSaved's question, until the server answered it

  function checkSaved() {
    const saved = Number(body.dataset.saved);
    if (!saved) return false;
    showSavedDayNotice();
    showSavedDays();
    const showSoon = setTimeout(() => { if (connection !== 'online') showOffline(); }, OFFLINE_AFTER);
    if (offlineNow()) setConnection('offline');
    const date = body.dataset.date;
    let answered = false;
    const ask = () => (answered ? Promise.resolve() : askWorker({ refresh: body.dataset.date })).then((answer) => {
      if (!answer?.online || answered) return;
      answered = true;
      recheck = null;
      if (answer.version) savedVersion = answer.version;
      clearTimeout(showSoon);
      setConnection('online');
      offlineNotice.hidden = true;
      for (const link of dayLinks) offerDay(link, true);
      if (!answer.changed) {
        saveDays();
        return;
      }
      if (answer.reload) location.reload(); // the day has passed
      // Unless the visitor went to another day meanwhile.
      else if (body.dataset.date === date && !switching) updateMenus(answer.before);
    });
    recheck = ask;
    ask().then(() => { if (!answered) showOffline(); }); // the server couldn't be reached
    return true;
  }

  // updateMenus shows the newer menus of the day shown that sw.js found (see checkSaved), given
  // the copy shown (before): only what changed, where the visitor is (see mergeMenus). A dish
  // opening or closing finishes first. Without the copy shown, or for newer menus built for
  // other CSS and JavaScript (after a deploy), all the menus fade in anew, as switching days
  // does (which loads the page again for another version), the visitor staying where they were
  // (see rememberPlace).
  async function updateMenus(before) {
    while (animating) await new Promise((resolve) => setTimeout(resolve, 50));
    const doc = await fetch(location.href, { headers: { 'X-Mensaplan-Page': '1' } })
      .then((response) => (response.ok ? response.text() : null))
      .then((html) => html && new DOMParser().parseFromString(html, 'text/html'))
      .catch(() => null);
    if (!doc || body.dataset.date !== doc.body.dataset.date || switching) return; // another day meanwhile
    if (!before || versionOf(doc) !== versionOf(document)) {
      switchDay(location.href, false, () => {}, true);
      return;
    }
    await mergeMenus(new DOMParser().parseFromString(before, 'text/html'), doc);
  }

  // mergeMenus puts the newer menus of doc in place of those shown, which came as old, but only
  // where the two differ: a dish whose name, description, price, allergens, nutrition or photo
  // changed, or that came or went, and a canteen whose name or hours changed, or that came or
  // went. Those fade out, change all at the same moment once their new photos are loaded
  // (at most SETTLE_WAIT), and fade back in; everything else stays as it is, so most of the
  // time nothing on the screen moves, and when only the days in the picker changed (every
  // morning) nothing shows at all. The open dish stays open, also when it changed, and the
  // page stays scrolled where it was. old and doc are compared rather than what is shown,
  // which this script changed (prices, order, the open dish).
  const CHANGE_FADE = 200;
  async function mergeMenus(old, doc) {
    const byId = (d) => new Map([...d.querySelectorAll('#canteens .canteen')].map((card) => [card.dataset.id, card]));
    const [oldCards, newCards, liveCards] = [byId(old), byId(doc), byId(document)];
    const [oldDishes, newDishes, liveDishes] = [dishesByKey(old), dishesByKey(doc), dishesByKey(document)];
    // The canteens that stay, to be changed dish by dish; the others change as a whole.
    const kept = new Set([...newCards.keys()].filter((id) => oldCards.has(id) && liveCards.has(id)
      && headOf(oldCards.get(id)) === headOf(newCards.get(id))));
    const cardOf = (dish) => dish.closest('.canteen').dataset.id;
    const liveList = (fresh) => liveCards.get(cardOf(fresh))?.querySelector(`.dishes[data-meal="${fresh.closest('.dishes').dataset.meal}"]`);
    // A dish in a list the canteen didn't have: the whole canteen changes.
    for (const fresh of newDishes.values()) {
      if (kept.has(cardOf(fresh)) && !liveList(fresh)) kept.delete(cardOf(fresh));
    }

    // What changes: [new, shown] pairs (shown is null for one that came), and what goes.
    const cardsIn = [...newCards].filter(([id]) => !kept.has(id)).map(([id, fresh]) => [fresh, liveCards.get(id) || null]);
    const cardsOut = [...liveCards].filter(([id]) => !newCards.has(id)).map(([, live]) => live);
    // A dish whose name changed is the same dish when it is at the same place in its list.
    const at = (dish) => `${cardOf(dish)}|${dish.closest('.dishes').dataset.meal}|${dish.dataset.order}`;
    const goneAt = new Map([...oldDishes].filter(([key]) => !newDishes.has(key)).map(([key, dish]) => [at(dish), key]));
    const renamed = new Map(); // its key now -> its key before
    for (const [key, fresh] of newDishes) {
      if (!oldDishes.has(key) && goneAt.has(at(fresh))) renamed.set(key, goneAt.get(at(fresh)));
    }
    const dishesIn = [];
    const orders = [];
    for (const [key, fresh] of newDishes) {
      if (!kept.has(cardOf(fresh))) continue;
      const was = oldDishes.get(renamed.get(key) || key);
      const live = liveDishes.get(renamed.get(key) || key);
      if (!was || !live) dishesIn.push([fresh, null]);
      else if (servedAs(was) !== servedAs(fresh)) dishesIn.push([fresh, live]);
      else if (live.dataset.order !== fresh.dataset.order) orders.push([live, fresh.dataset.order]);
    }
    const renamedFrom = new Set(renamed.values());
    const dishesOut = [...liveDishes]
      .filter(([key, live]) => !newDishes.has(key) && !renamedFrom.has(key) && kept.has(cardOf(live)))
      .map(([, live]) => live);

    const going = [...cardsOut, ...dishesOut, ...[...cardsIn, ...dishesIn].map(([, live]) => live).filter(Boolean)];
    const coming = [...cardsIn, ...dishesIn].map(([fresh]) => fresh);
    // Their photos as the mode wants them, before they load; only now, as old and doc had to be
    // compared as the server sent them.
    for (const el of coming) showPhotos(el);
    // Where the dishes that came go, before they leave doc for this page: a page parsed by
    // DOMParser loads no photos, so the photos below couldn't be loaded there.
    const listFor = new Map(dishesIn.filter(([, live]) => !live).map(([fresh]) => [fresh, liveList(fresh)]));
    for (const el of coming) document.adoptNode(el);
    // The open dish's new copy, when it changed, opens with its large photo, loaded first.
    const openNow = settings.openAll === true ? null : grid.querySelector('.dish details[open]')?.closest('.dish');
    const openFresh = openNow && dishesIn.find(([, live]) => live === openNow)?.[0];
    const decoded = (src) => {
      const img = new Image();
      img.src = src;
      return img.decode().catch(() => {});
    };
    const photos = [
      ...dishesIn.map(([fresh]) => fresh.querySelector('.thumb')),
      ...cardsIn.flatMap(([card]) => [...card.querySelectorAll(`.dishes[data-meal="${state.meal}"] .thumb`)]),
    ].filter(Boolean).map((img) => decoded(img.getAttribute('src')));
    let openReady = false; // read when the dish opens, which mustn't wait (see below)
    const openPhoto = openFresh ? loadPhoto(openFresh.querySelector('details'), SETTLE_WAIT) : Promise.resolve(false);
    openPhoto.then((ok) => { openReady = ok; });
    const fades = reduceMotion.matches ? []
      : going.map((el) => el.animate([{ opacity: 1 }, { opacity: 0 }], { duration: CHANGE_FADE, fill: 'forwards' }));
    await Promise.all([
      Promise.race([Promise.all([...photos, openPhoto]), new Promise((resolve) => setTimeout(resolve, SETTLE_WAIT))]),
      ...fades.map((fade) => fade.finished.catch(() => {})),
    ]);
    while (animating) await new Promise((resolve) => setTimeout(resolve, 50));
    if (switching || body.dataset.date !== doc.body.dataset.date) return; // another day meanwhile

    // All at once, between two frames: where the visitor is, the changes, then back there.
    const open = settings.openAll === true ? null : grid.querySelector('.dish details[open]')?.closest('.dish');
    const openState = open && { key: dishKey(open), nutrition: nutritionShown(open) };
    const place = placeOnScreen(open);
    const replaced = new Map();
    for (const [fresh, live] of [...dishesIn, ...cardsIn]) {
      if (live) {
        live.replaceWith(fresh);
        replaced.set(live, fresh);
      } else if (fresh.matches('.canteen')) {
        grid.append(fresh); // laid out with the others below (see placeCards)
      } else {
        listFor.get(fresh).append(fresh);
      }
    }
    for (const el of [...cardsOut, ...dishesOut]) el.remove();
    for (const [live, order] of orders) live.dataset.order = order;
    showAroundMenus(doc);

    const added = coming.flatMap((el) => (el.matches('.dish') ? [el] : [...el.querySelectorAll('.dish')]));
    // Loaded above: no need to wait for it to come near the screen (a lazy photo in the meal
    // not shown wouldn't load at all in Safari).
    for (const [fresh] of dishesIn) {
      const thumb = fresh.querySelector('.thumb');
      if (thumb) thumb.loading = 'eager';
    }
    cards = [...grid.querySelectorAll('.canteen')];
    for (const [card] of cardsIn) {
      markFavourite(card);
      for (const list of card.querySelectorAll('.dishes')) addBudgetLabel(list);
    }
    showPrices(added);
    markStarred(added);
    const lists = new Set([...added, ...orders.map(([live]) => live)].map((dish) => dish.parentElement));
    for (const list of lists) sortDishes(list);
    if (settings.openAll === true) {
      for (const dish of added) openFully(dish.querySelector('details'));
    }
    // The open dish, if it changed or its canteen did, opens again in its new copy.
    const reopened = openState && !open.isConnected
      ? replaced.get(open) || [...grid.querySelectorAll('.dish')].find((dish) => dishKey(dish) === openState.key) : null;
    let waiting = null;
    if (reopened) {
      const details = reopened.querySelector('details');
      reopen(details, openState.nutrition);
      if (reopened === openFresh) {
        setExpanded(details, openReady);
      } else {
        reopened.style.opacity = '0'; // until its large photo is there, see below
        waiting = reopened;
      }
    }
    searchText = buildSearchText();
    showLanguage(); // the new elements' attributes
    showDistances();
    refreshStatus();
    apply();
    markCalendar();
    showOtherDay();
    if (place) {
      const anchor = replaced.get(place.el) || (place.el === open && reopened) || place.el;
      if (anchor.isConnected) window.scrollBy(0, anchor.getBoundingClientRect().top - place.top);
    }

    for (const el of coming) {
      if (el !== waiting && !reduceMotion.matches) el.animate([{ opacity: 0 }, { opacity: 1 }], { duration: CHANGE_FADE, easing: 'ease-out' });
    }
    saveDays();
    if (waiting) {
      setExpanded(waiting.querySelector('details'), await loadPhoto(waiting.querySelector('details'), CHANGE_FADE));
      waiting.style.opacity = '';
      if (!reduceMotion.matches) waiting.animate([{ opacity: 0 }, { opacity: 1 }], { duration: CHANGE_FADE, easing: 'ease-out' });
    }
  }

  // dishesByKey lists the dishes of a page by their key (see dishKey), each with which of the
  // dishes of that name in its list it is, in the source's order: a canteen may serve a dish
  // twice, at two counters.
  function dishesByKey(d) {
    const dishes = [...d.querySelectorAll('#canteens .dish')].sort((a, b) => a.dataset.order - b.dataset.order);
    const map = new Map();
    for (const dish of dishes) {
      let n = 0;
      while (map.has(`${dishKey(dish)}|${n}`)) n++;
      map.set(`${dishKey(dish)}|${n}`, dish);
    }
    return map;
  }

  // What the server sent for a dish, but for its place in the list, and for a canteen, but for
  // its dishes: what tells whether it changed (see mergeMenus).
  const servedAs = (dish) => dish.outerHTML.replace(/ data-order="\d+"/, '');
  function headOf(card) {
    const copy = card.cloneNode(true);
    for (const list of copy.querySelectorAll('.dishes')) list.remove();
    return copy.outerHTML;
  }

  // placeOnScreen notes what to keep in place on the screen while the menus change: the open
  // dish, or else the card closest to the top of the screen, with how far from the top it is.
  function placeOnScreen(open) {
    const below = topbar.getBoundingClientRect().bottom;
    const el = open || [...grid.querySelectorAll('.canteen')]
      .filter((card) => card.offsetParent && card.getBoundingClientRect().bottom > below)
      .sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top)[0];
    return el && { el, top: el.getBoundingClientRect().top };
  }

  const nutritionShown = (dish) => dish.querySelector('[data-nutrition-toggle]')?.getAttribute('aria-expanded') === 'true';

  // reopen opens a dish again as it was, its list of all nutrition values too if that showed;
  // its large photo is up to the caller.
  function reopen(details, nutrition) {
    addDetail(details);
    addSummary(details);
    details.open = true;
    const toggle = details.querySelector('[data-nutrition-toggle]');
    if (nutrition && toggle) {
      toggle.setAttribute('aria-expanded', 'true');
      addNutrition(details).hidden = false;
    }
  }

  // rememberPlace notes where the visitor is in the menus, for restorePlace to bring them back
  // there once newer menus replaced them: the open dish (only one is open, see toggleDish), with
  // its list of all nutrition values, and the card closest to the top of the screen, each with
  // how far from the top of the screen it is. A dish is known by its canteen, meal and name.
  const dishKey = (dish) => [dish.closest('.canteen').dataset.id, dish.closest('.dishes').dataset.meal, dish.dataset.name].join('|');
  function rememberPlace() {
    const top = (el) => el.getBoundingClientRect().top;
    const below = topbar.getBoundingClientRect().bottom;
    const card = [...grid.querySelectorAll('.canteen')]
      .filter((c) => c.offsetParent && c.getBoundingClientRect().bottom > below)
      .sort((a, b) => top(a) - top(b))[0];
    const open = settings.openAll === true ? null : grid.querySelector('.dish details[open]')?.closest('.dish');
    return {
      card: card && { id: card.dataset.id, top: top(card) },
      open: open && {
        key: dishKey(open),
        top: top(open),
        nutrition: nutritionShown(open),
      },
    };
  }

  // restorePlace opens the dish that was open again, with its large photo once loaded (within a
  // moment), and scrolls so that it, or else the card, is where it was on the screen.
  async function restorePlace(place) {
    let anchor = null;
    let at = 0;
    const dish = place.open && [...grid.querySelectorAll('.dish')].find((d) => dishKey(d) === place.open.key);
    if (dish) {
      const details = dish.querySelector('details');
      reopen(details, place.open.nutrition);
      setExpanded(details, await loadPhoto(details, 1000));
      [anchor, at] = [dish, place.open.top];
    } else if (place.card) {
      anchor = grid.querySelector(`.canteen[data-id="${CSS.escape(place.card.id)}"]`);
      at = place.card.top;
    }
    if (anchor?.offsetParent) window.scrollTo(0, window.scrollY + anchor.getBoundingClientRect().top - at);
  }

  // askWorker sends sw.js a message and waits for its answer; undefined if it has none.
  function askWorker(message) {
    const worker = navigator.serviceWorker?.controller;
    if (!worker) return Promise.resolve(undefined);
    return new Promise((resolve) => {
      const channel = new MessageChannel();
      channel.port1.onmessage = (e) => resolve(e.data);
      worker.postMessage(message, [channel.port2]);
    });
  }

  // showOffline shows the offline notice, with the time the menus shown were saved, or came
  // from the server.
  function showOffline() {
    const saved = Number(body.dataset.saved) || shownAt;
    offlineNotice.hidden = false;
    setText(document.getElementById('offline-text'), 'offline', mode()
      ? `${isoDate(saved)}T${new Intl.DateTimeFormat('en-GB', {
        timeZone: 'Europe/Zurich', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
      }).format(saved)}`
      : new Intl.DateTimeFormat('de-CH', {
        timeZone: 'Europe/Zurich', day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit',
      }).format(saved).replace(',', ''));
  }

  // Offline, only the days the worker saved can open: any other would wait for a connection
  // that isn't there (iPhones in flight mode don't fail such a request, they keep it waiting),
  // with the placeholders up. So the picker greys them out when it opens offline, and a day
  // picked offline opens only once the worker confirms it has it. A worker that doesn't answer
  // in time (one from before this question existed) is trusted as before; no worker at all
  // means no saved days.
  function savedDaysNow() {
    const answer = askWorker({ savedDays: true }).then((days) => (Array.isArray(days) ? days : []));
    const unsure = new Promise((resolve) => setTimeout(resolve, 500, null));
    return Promise.race([answer, unsure]);
  }
  function reachable(link) {
    if (!offlineNow()) return Promise.resolve(true);
    return savedDaysNow().then((days) => days === null || days.includes(dayOf(link)));
  }
  function markOfflineDays() {
    if (!offlineNow()) return;
    savedDaysNow().then((days) => {
      if (days === null) return;
      for (const link of dayLinks) {
        if (link.getAttribute('aria-current') !== 'page' && !days.includes(dayOf(link))) offerDay(link, false);
      }
    });
  }
  // Back online, a page from the network offers every day again (a saved one waits for its
  // check, see checkSaved).
  window.addEventListener('online', () => {
    if (!body.dataset.saved) for (const link of dayLinks) offerDay(link, true);
  });

  // showSavedDays leaves only the saved days pickable; the others are greyed out in place, so
  // the weeks keep their shape.
  function showSavedDays() {
    const days = (body.dataset.savedDays || '').split(' ');
    for (const link of dayLinks) offerDay(link, days.includes(dayOf(link)));
  }

  function offerDay(link, on) {
    link.classList.toggle('unsaved', !on);
    if (on) {
      link.removeAttribute('aria-disabled');
      link.removeAttribute('tabindex');
    } else {
      link.setAttribute('aria-disabled', 'true');
      link.tabIndex = -1;
    }
  }

  // A saved page is saved for its day, so it lacks the server's note when the address has no
  // day and today has no menus ("No menus for Saturday 31 October. Showing Monday 2 November.").
  function showSavedDayNotice() {
    if (new URL(location.href).searchParams.has('day') || body.dataset.date === zurichDate()) return;
    const long = (lang, date) => (mode() ? isoDate(date) : new Intl.DateTimeFormat(lang === 'de' ? 'de-CH' : 'en-GB', {
      timeZone: 'Europe/Zurich', weekday: 'long', day: 'numeric', month: 'long',
    }).format(date));
    const shown = new Date(`${body.dataset.date}T12:00:00Z`);
    const el = Object.assign(document.createElement('p'), { className: 'notice' });
    el.append(...['en', 'de'].map((lang) => {
      const [first, second] = [long(lang, new Date()), long(lang, shown)];
      return Object.assign(document.createElement('span'), {
        lang, textContent: textIn(lang, 'noMenusToday').replace('%s', first).replace('%s', second),
      });
    }));
    offlineNotice.after(el);
  }

  // The version of the static files that is current, for sw.js to save every day with (see
  // save there): this page's, unless sw.js saved a newer one since the page opened (a deploy,
  // see checkSaved).
  let savedVersion = versionOf(document);
  function saveDays() {
    const today = zurichDate();
    const days = dayLinks.map(dayOf).filter((day) => day >= today);
    navigator.serviceWorker.ready.then((registration) => registration.active?.postMessage({ save: days, version: savedVersion }));
  }

  // ---------- the connection ----------
  //
  // sw.js sees every request to the server, so it knows best whether the server can be
  // reached, and tells this page whenever that changes (see the connection in sw.js); the
  // device's own word only counts when it says offline, as iPhones say they are online in
  // flight mode too. So every PROBE_EVERY while the page is in view, sw.js asks the server
  // (a few hundred bytes); also as soon as the page comes back into view or the device says it
  // is online. That way going offline is noticed also while nothing is tapped, and coming back
  // too. While offline, the notice shows whatever day is shown and the picker offers only the
  // saved days. Once the server answers again, the notice goes, every day is offered again, and
  // a saved copy being shown is checked (see checkSaved).

  const PROBE_EVERY = 10000;

  function setConnection(state) {
    if ((state !== 'online' && state !== 'offline') || state === connection) return;
    connection = state;
    if (state === 'offline') {
      showOffline();
      markOfflineDays();
      return;
    }
    offlineNotice.hidden = true;
    for (const link of dayLinks) offerDay(link, true);
    if (recheck) recheck();
    else saveDays();
  }

  function probe() {
    if (document.visibilityState === 'visible') askWorker({ probe: true }).then(setConnection);
  }
  setInterval(probe, PROBE_EVERY);
  document.addEventListener('visibilitychange', probe);
  window.addEventListener('online', probe);
  window.addEventListener('offline', () => setConnection('offline'));
  navigator.serviceWorker?.addEventListener('message', (e) => setConnection(e.data?.connection));
  // Messages from sw.js otherwise wait for DOMContentLoaded, which a script from elsewhere
  // (Cloudflare's analytics) holds up while it hangs in flight mode.
  navigator.serviceWorker?.startMessages?.();

  function keepOffline() {
    if (!('serviceWorker' in navigator)) return;
    navigator.serviceWorker.register('/sw.js').catch(() => { /* no offline copies, nothing else changes */ });
    // A worker still running may know it is offline already. That it was online is no news: it
    // may have been, before the connection went.
    askWorker({ connection: true }).then((state) => { if (state === 'offline') setConnection(state); });
    // A saved page saves the days once the check finds the server (see checkSaved).
    if (!checkSaved()) saveDays();
  }

  // ---------- using the site as an app ----------
  //
  // On phones and tablets the settings offer to add the site to the home screen, from where
  // it opens full screen (see manifest.json). Chrome on Android can do that itself: it offers
  // it with the beforeinstallprompt event, and the button then opens Chrome's own dialog.
  // Everywhere else the button opens a sheet that shows how. Once the site runs from the home
  // screen, the entry is gone.

  const appSetting = document.getElementById('app-setting');
  const installSheet = document.getElementById('install');
  // iPads report themselves as Macs, but Macs have no touch screen.
  const isIOS = /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  const isAndroid = /Android/.test(navigator.userAgent);
  const runsAsApp = window.matchMedia('(display-mode: standalone)').matches || navigator.standalone === true;
  let installPrompt = null;

  function showAppSetting() {
    appSetting.hidden = runsAsApp || !(isIOS || isAndroid);
    appSetting.querySelector('[data-guide]').hidden = installPrompt !== null;
    appSetting.querySelector('[data-prompt]').hidden = installPrompt === null;
  }

  window.addEventListener('beforeinstallprompt', (e) => {
    e.preventDefault(); // no install banner of Chrome's own: the settings offer it
    installPrompt = e;
    showAppSetting();
  });
  window.addEventListener('appinstalled', () => { appSetting.hidden = true; });

  document.getElementById('app-install').addEventListener('click', () => {
    if (installPrompt) {
      installPrompt.prompt();
      installPrompt = null; // usable once; Chrome sends a new one if the visitor said no
      showAppSetting();
      return;
    }
    for (const steps of installSheet.querySelectorAll('[data-os]')) {
      steps.hidden = steps.dataset.os !== (isIOS ? 'ios' : 'android');
    }
    openSheet(installSheet);
  });
  closesSheet(installSheet, document.getElementById('close-install'));
  swipeCloses(installSheet);

  // ---------- start ----------
  //
  // Apply the saved settings while the placeholder cards are showing, then swap them for the
  // menus. This all happens before the browser draws again, so nothing visibly jumps.

  // The settings applied to the day's menus: here, and for each day switched to (showDay).
  function setUpMenus() {
    showPrices();
    for (const card of cards) markFavourite(card);
    markStarred([...document.querySelectorAll('.dish')]);
    for (const list of document.querySelectorAll('.dishes')) addBudgetLabel(list);
    sortAllDishes();
    if (settings.openAll === true) openAll(true);
    showDistances();
    refreshStatus();
    apply();
  }

  function markFavourite(card) {
    card.querySelector('[data-favourite]').setAttribute('aria-pressed', String(settings.fav.includes(card.dataset.id)));
  }

  // Each list of dishes gets an "Over budget" label, shown above the dishes over the budget.
  function addBudgetLabel(list) {
    const label = Object.assign(document.createElement('li'), { className: 'over-budget', hidden: true });
    setText(label, 'overBudget');
    list.append(label);
  }

  showLanguage();
  showPhotos();
  if (mode() === 'informatiker') nerdText();
  labelSelects();
  showSettingsSheet();
  showAppSetting();
  showMealLabel();
  setUpMenus();
  root.classList.remove('loading');
  lastLayout = '';
  placeCards(); // again, now that the cards can be measured
  // The menus show once the photos on the first screen are there, fading in over the
  // placeholders if those showed (see boot.js). Nothing is drawn while this is checked.
  const shown = () => {
    if (switching) return; // new menus came meanwhile (see checkSaved), shown by switchDay
    if (root.classList.contains('waiting')) fadeInMenus();
    root.classList.remove('loading');
    placeCards(); // if anything changed while hidden
  };
  const firstScreen = firstPhotos();
  if (firstScreen.length) {
    root.classList.add('loading');
    photosSettled(firstScreen).then(shown);
  } else {
    shown();
  }
  markCalendar();
  showOtherDay();
  setShift(0);
  setInterval(() => { refreshStatus(); markCalendar(); showOtherDay(); }, 60 * 1000);
  if (settings.near === true) locate();
  keepOffline();
  // The usage report goes out a few seconds after the menus are up, so it never holds
  // anything up; a failure changes nothing (see sendStats).
  const STATS_KEY = 'mp-stats'; // the day of the last report
  const STATS_DELAY = 3000;
  setTimeout(() => { try { sendStats(); } catch { /* no report today */ } }, STATS_DELAY);

  // ---------- anonymous usage report ----------
  //
  // Once a day (Zurich time) per browser, the page tells the server which features are on, so
  // the operator sees what is used. Only whether each is on, never its contents: whether
  // allergens are hidden, not which (that would be health data); how many canteens and dishes
  // are starred, in ranges, not which. No identifier is sent, and the server only adds the report to the day's totals
  // (see internal/stats). It is sent only when the server asks for reports (data-stats), and
  // never when the visitor turned the setting off, or the browser asks sites not to track
  // (Global Privacy Control, Do Not Track). The day of the last report is kept in its own
  // localStorage key, apart from the settings; without storage, no report is sent, so a
  // browser that can't remember it never counts twice.

  function sendStats() {
    if (body.dataset.stats !== 'on' || settings.stats === false || offlineNow()) return;
    if (navigator.globalPrivacyControl === true || navigator.doNotTrack === '1') return;
    if (typeof navigator.sendBeacon !== 'function') return;
    const today = zurichDate();
    try {
      if (localStorage.getItem(STATS_KEY) === today) return;
      localStorage.setItem(STATS_KEY, today);
    } catch {
      return;
    }
    const yesNo = (on) => (on ? 'yes' : 'no');
    // A count in ranges (Fields in internal/stats), never the exact number above 2.
    const amount = (n) => (n <= 2 ? String(n) : n <= 5 ? '3-5' : n <= 10 ? '6-10' : '11+');
    const report = {
      v: 1,
      app: yesNo(runsAsApp),
      lang: language(),
      theme: ['light', 'dark'].includes(settings.theme) ? settings.theme : 'system',
      price: priceGroup(),
      diet: ['vegetarian', 'vegan'].includes(settings.diet) ? settings.diet : 'all',
      allergens: yesNo(settings.hide.length > 0),
      campuses: yesNo(settings.campuses.length > 0),
      favourites: amount(settings.fav.length),
      stars: amount(settings.star.length),
      near: yesNo(settings.near === true),
      open: yesNo(settings.open === true),
      budget: yesNo(hasBudget()),
      search: yesNo(settings.search === true),
      openAll: yesNo(settings.openAll === true),
      noFooter: yesNo(settings.noFooter === true),
    };
    const sent = navigator.sendBeacon('/api/stats', new Blob([JSON.stringify(report)], { type: 'application/json' }));
    if (!sent) {
      try { localStorage.removeItem(STATS_KEY); } catch { /* tried again tomorrow */ }
    }
  }
})();
