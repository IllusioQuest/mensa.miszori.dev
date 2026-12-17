// The admin page (see package admin) keeps itself up to date: every minute this fetches the page
// again and replaces the parts that changed (see LIVE), and the charts' data, /admin/data.json.
//
// The charts are on timelines, such as the server's load minute by minute over the last 7
// days, and some totals day by day over the last 90. The charts of a timeline share its window: zooming or scrolling one moves them all, and pointing at one shows the values
// at that time in all of them.
//
// Zoom: the range buttons, the zoom buttons, pinching (touch screen or trackpad), Ctrl or ⌘
// with the mouse wheel, double-click (with Shift: out), or + and − on a focused chart.
// Scroll: drag a chart sideways, swipe sideways on a trackpad, drag in the overview above the
// charts, or ← and → on a focused chart.
'use strict';

// The theme set on the site (boot.js does the same there), before the page is drawn.
try {
  const theme = JSON.parse(localStorage.getItem('mp') || '{}')?.theme;
  if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
} catch { /* the device's theme */ }

const SVG_NS = 'http://www.w3.org/2000/svg';
const PAD = { l: 46, r: 6, t: 10, b: 22 }; // room around the plot for the axes' labels
const REFRESH = 60000;

// ---- numbers as text ----

function count(v) {
  if (!Number.isInteger(v)) return v.toFixed(1);
  return v < 10000 ? String(v) : v.toLocaleString('en').replace(/,/g, ' ');
}
const ms = (v) => (v >= 1000 ? `${+(v / 1000).toFixed(2)} s` : `${+v.toFixed(1)} ms`);
const mib = (v) => `${Math.round(v)} MiB`;
const pct = (v) => `${v < 10 ? +v.toFixed(1) : Math.round(v)}%`;

// niceMax returns a round number at least as large as every value and floor: 1, 2, 2.5 or 5
// times a power of ten (as in admin.go).
function niceMax(values, floor) {
  let top = floor;
  for (const v of values) if (v != null && v > top) top = v;
  if (top <= 0) return 1;
  const pow = 10 ** Math.floor(Math.log10(top));
  for (const step of [1, 2, 2.5, 5, 10]) if (top <= step * pow + 1e-9) return step * pow;
  return 10 * pow;
}

// ---- times: everything in Zurich time ----

const zurich = new Intl.DateTimeFormat('en-GB', {
  timeZone: 'Europe/Zurich', weekday: 'short', day: '2-digit', month: '2-digit', year: 'numeric',
  hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
});
// local returns a Unix time's parts in Zurich: weekday, day, month, year, hour, minute.
function local(unix) {
  const p = {};
  for (const { type, value } of zurich.formatToParts(new Date(unix * 1000))) p[type] = value;
  return p;
}
// offset is Zurich's offset from UTC at a Unix time, in minutes.
function offset(unix) {
  const p = local(unix);
  return Math.round((Date.UTC(+p.year, +p.month - 1, +p.day, +p.hour, +p.minute) / 1000 - unix) / 60);
}
const clockText = new Intl.DateTimeFormat('en-GB', {
  timeZone: 'Europe/Zurich', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
});
const dayText = (p) => `${p.weekday} ${p.day}.${p.month}.`;
const timeText = (p) => `${p.hour}:${p.minute}`;

// ---- what each chart shows ----

// Sums, highest values and averages over a range of slots, ignoring missing ones (null). All
// return null when every slot in the range is missing.
const sum = (key) => (d, s, e) => {
  let t = null;
  for (let i = s; i < e; i++) if (d[key][i] != null) t += d[key][i];
  return t;
};
const highest = (key) => (d, s, e) => {
  let t = null;
  for (let i = s; i < e; i++) if (d[key][i] != null && (t == null || d[key][i] > t)) t = d[key][i];
  return t;
};
const average = (key) => (d, s, e) => {
  let t = 0;
  let n = 0;
  for (let i = s; i < e; i++) if (d[key][i] != null) { t += d[key][i]; n++; }
  return n ? t / n : null;
};
// p95 adds up the page-time histograms of the range and returns the upper bound of the bucket
// the 95th percentile falls in (percentile in admin.go). Slower than the last bound counts as
// twice that bound. Null without page requests.
const p95 = (d, s, e) => {
  const h = new Array(d.bounds.length + 1).fill(0);
  let n = 0;
  for (let i = s; i < e; i++) {
    if (!d.page[i]) continue;
    d.page[i].forEach((c, j) => { h[j] += c; n += c; });
  }
  if (!n) return null;
  const need = Math.ceil(n * 0.95);
  let seen = 0;
  for (let j = 0; j < h.length; j++) {
    seen += h[j];
    if (seen >= need) return j < d.bounds.length ? d.bounds[j] : 2 * d.bounds[d.bounds.length - 1];
  }
  return null;
};

const CHARTS = {
  requests: { kind: 'bars', value: sum('requests'), format: count, min: 10 },
  errors: { kind: 'bars', value: sum('errors'), format: count, min: 2, className: 'critical' },
  page: { kind: 'line', value: p95, format: (v) => `≤ ${ms(v)}`, axis: ms, min: 50 },
  memory: { kind: 'line', value: highest('memory'), format: mib, min: 64 },
  cpu: { kind: 'line', value: average('cpu'), format: pct, min: 5 },
  browsers: { kind: 'bars', value: sum('browsers'), format: count, min: 5 },
  usageRequests: { kind: 'bars', value: sum('requests'), format: count, min: 10 },
  firstOpen: { kind: 'bars', value: sum('reports'), format: count, min: 5 },
  // The values of one field of the usage reports, each day's bar split by their shares.
  feature: {
    kind: 'stack',
    value: sum('total'),
    format: (v) => `${count(v)} ${v === 1 ? 'report' : 'reports'}`,
    parts: (d, s, e) => d.parts.map((p) => {
      let n = 0;
      for (let i = s; i < e; i++) n += p.counts[i] ?? 0;
      return n;
    }),
  },
};

// ---- the two kinds of timeline ----

// A timeline's data has one value per slot: a minute or a day. These say how long a slot is,
// how they may be grouped into a chart's bars, and how to name them.
const KINDS = {
  minutes: {
    minSpan: 30, // the most zoomed in: 30 minutes
    groups: [1, 5, 10, 30, 60, 180, 360],
    groupName: { 1: '1 minute', 5: '5 minutes', 10: '10 minutes', 30: '30 minutes', 60: '1 hour', 180: '3 hours', 360: '6 hours' },
    ticks: [10, 30, 60, 180, 360, 720, 1440, 2880],
    unix: (d, i) => d.start + i * 60,
    // align: where groups and ticks of size g start, as k: slots i with (i + k) % g == 0.
    // Groups and ticks of more than an hour follow Zurich's clock.
    align(d, g, from) {
      const minute = d.start / 60;
      return g <= 60 ? minute % g : (minute + offset(d.start + Math.floor(from) * 60)) % g;
    },
    name(d, s, e) {
      const a = local(this.unix(d, s));
      if (e - s === 1) return `${dayText(a)} ${timeText(a)}`;
      const b = local(this.unix(d, e));
      return `${dayText(a)} ${timeText(a)}–${b.day === a.day ? '' : `${dayText(b)} `}${timeText(b)}`;
    },
    tick(d, i) {
      const p = local(this.unix(d, i));
      return p.hour === '00' && p.minute === '00' ? dayText(p) : timeText(p);
    },
    quarter: 360, // slots in 6 hours, for the lines at 00:00, 06:00, 12:00 and 18:00
    hourAt(d, i) { return Number(local(this.unix(d, i)).hour); },
  },
  // Days, from data.start (YYYY-MM-DD): the reports of one row of the usage table.
  days: {
    minSpan: 7,
    groups: [1, 7],
    groupName: { 1: '1 day', 7: '1 week' },
    ticks: [1, 2, 7, 14, 28],
    date(d, i) {
      const [y, m, day] = d.start.split('-').map(Number);
      return new Date(Date.UTC(y, m - 1, day + i));
    },
    // Weeks and weekly ticks start on Mondays.
    align(d, g) { return g % 7 ? 0 : (this.date(d, 0).getUTCDay() + 6) % 7; },
    text(date, weekday = true) {
      const dd = String(date.getUTCDate()).padStart(2, '0');
      const mm = String(date.getUTCMonth() + 1).padStart(2, '0');
      return `${weekday ? `${['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'][date.getUTCDay()]} ` : ''}${dd}.${mm}.`;
    },
    name(d, s, e) {
      return e - s === 1 ? this.text(this.date(d, s)) : `${this.text(this.date(d, s))}–${this.text(this.date(d, e - 1))}`;
    },
    tick(d, i) { return this.text(this.date(d, i), false); },
  },
  // One day's clock, in 10-minute slots: when something happens in a day.
  clock: {
    minSpan: 12,
    groups: [1, 3, 6],
    groupName: { 1: '10 minutes', 3: '30 minutes', 6: '1 hour' },
    ticks: [3, 6, 12, 18, 36],
    busiest: true, // without pointing, the readout shows the busiest slot, not the latest
    align: () => 0,
    hm: (i) => `${String(Math.floor(i / 6)).padStart(2, '0')}:${String((i % 6) * 10).padStart(2, '0')}`,
    name(d, s, e) { return `${this.hm(s)}–${this.hm(e)}`; },
    tick(d, i) { return this.hm(i); },
    quarter: 36,
    hourAt: (d, i) => (i / 6) % 24,
  },
};

const mod = (a, b) => ((a % b) + b) % b;

// The browsers and requests over 90 days, in 10-minute slots (usageData in admin.go). Only the
// last days have a value per slot; before data.fine, a day has one total, so wherever the
// window reaches into those days, the bars are whole days or weeks.
KINDS.usage = {
  minSpan: 6, // an hour
  slotSeconds: 600,
  groups: [1, 3, 6, 18, 36, 144, 1008],
  groupName: { 1: '10 minutes', 3: '30 minutes', 6: '1 hour', 18: '3 hours', 36: '6 hours', 144: '1 day', 1008: '1 week' },
  minGroup: (d, from) => (from < d.fine ? 144 : 1),
  ticks: [3, 6, 18, 36, 72, 144, 288, 1008, 2016],
  overviewGroup: 144, // the overview shows days: the older ones have nothing finer
  unix: (d, i) => d.start + i * 600,
  // Groups and ticks of an hour or more follow Zurich's clock; weeks start on Mondays (the
  // Unix epoch was a Thursday, 3 days after one).
  align(d, g, from) {
    const slot = d.start / 600;
    const shift = g >= 6 ? offset(d.start + Math.floor(from) * 600) / 10 : 0;
    return mod(slot + shift + (g % 1008 ? 0 : 3 * 144), g);
  },
  // name names slots s to e: a bar of size g, or without g the window shown.
  name(d, s, e, g) {
    const a = local(this.unix(d, s));
    if (g >= 1008) return `week of ${dayText(a)}`;
    if (g >= 144 && e - s >= 138) return dayText(a); // a whole day (138 or 150 slots when the clock changes)
    const b = local(this.unix(d, e));
    if (!g && e - s >= 144) return `${dayText(a)}–${dayText(local(this.unix(d, e - 1)))}`;
    return e - s === 1 ? `${dayText(a)} ${timeText(a)}` : `${dayText(a)} ${timeText(a)}–${b.day === a.day ? '' : `${dayText(b)} `}${timeText(b)}`;
  },
  // midnight is the slot where the i-th day from the first begins, in Zurich time.
  midnight(d, i) {
    const first = local(d.start + 43200);
    const noon = Date.UTC(+first.year, +first.month - 1, +first.day + i, 12) / 1000; // that day's noon, read as UTC
    const evening = noon - 43200 - 3600; // about the evening before: the offset at midnight
    return (noon - 43200 - offset(evening - offset(evening) * 60) * 60 - d.start) / 600;
  },
  // groupsFor makes bars of days or weeks from real midnights, so they stay whole days also
  // across a change of the clock; smaller bars use the regular grid.
  groupsFor(d, g, from, to) {
    if (g < 144) return null;
    const step = g / 144; // days per bar
    let i = Math.floor(from / 144) - 1;
    while (this.midnight(d, i + 1) <= from) i++;
    if (step === 7) {
      const weekday = (new Date((d.start + 43200 + i * 86400) * 1000).getUTCDay() + 6) % 7; // 0 = Monday
      i -= weekday;
    }
    const groups = [];
    for (; this.midnight(d, i) < to; i += step) {
      groups.push([Math.max(this.midnight(d, i), 0), Math.min(this.midnight(d, i + step), this.n ?? Infinity)]);
    }
    return groups;
  },
  tick(d, i, every) {
    const p = local(this.unix(d, i + (every >= 144 ? 6 : 0)));
    if (every >= 144) return `${p.day}.${p.month}.`;
    return p.hour === '00' && p.minute === '00' ? dayText(p) : timeText(p);
  },
  quarter: 36,
  hourAt(d, i) { return Number(local(this.unix(d, i)).hour); },
};

const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);

class Timeline {
  constructor(root) {
    this.root = root;
    this.kind = KINDS[root.dataset.timeline];
    this.initial = Number(root.dataset.initial);
    this.data = null;
    this.from = 0;
    this.to = 0;
    this.follow = true; // the window ends now, and moves on with each update
    this.hover = null; // the slot pointed at, or null
    this.info = root.querySelector('.tl-info');
    this.overview = root.querySelector('.overview'); // optional
    this.series = root.dataset.overview; // the series the overview shows, if there is one
    this.spanButtons = [...root.querySelectorAll('button[data-span]')];
    this.charts = [...root.querySelectorAll('[data-chart]')].map((el) => ({
      ...CHARTS[el.dataset.chart],
      name: el.querySelector('.chart-title').textContent,
      plot: el.querySelector('.plot'),
      readout: el.querySelector('.readout'),
      legend: el.querySelector('.legend'), // for split bars
    }));
    for (const b of this.spanButtons) {
      b.addEventListener('click', () => this.preset(Number(b.dataset.span)));
    }
    for (const b of root.querySelectorAll('button[data-zoom]')) {
      b.addEventListener('click', () => this.zoom(Number(b.dataset.zoom), this.follow ? this.to : (this.from + this.to) / 2));
    }
    for (const c of this.charts) this.bindPlot(c);
    this.bindOverview();
    new ResizeObserver(() => this.render()).observe(root);
  }

  // n is the number of slots: the length of every series.
  get n() { return this.data ? this.data[this.key].length : 0; }

  // setData takes new data. The window keeps showing the same times, or keeps ending now.
  setData(d) {
    const first = !this.data;
    let shift = 0;
    if (first) this.key = Object.keys(d).find((k) => Array.isArray(d[k]) && k !== 'bounds');
    if (!first && d.start !== this.data.start) {
      shift = typeof d.start === 'number'
        ? (d.start - this.data.start) / (this.kind.slotSeconds || 60)
        : Math.round((Date.parse(d.start) - Date.parse(this.data.start)) / 86400000);
    }
    const span = this.to - this.from;
    this.data = d;
    this.overviewBars = null;
    if (first) this.preset(this.initial);
    else if (this.follow) this.setWindow(this.n - span, this.n);
    else this.setWindow(this.from - shift, this.to - shift);
  }

  // setWindow shows slots from to to, kept within the data and the zoom limits.
  setWindow(from, to) {
    if (!this.data) return;
    const n = this.n;
    const span = Math.min(Math.max(to - from, this.kind.minSpan), n);
    from = Math.min(Math.max(from, 0), n - span);
    this.from = from;
    this.to = from + span;
    this.follow = this.to >= n - 1e-6;
    this.render();
  }

  // zoom makes the window factor times as long, keeping slot at in place.
  zoom(factor, at) {
    const span = Math.min(Math.max((this.to - this.from) * factor, this.kind.minSpan), this.n);
    const from = at - (at - this.from) * (span / (this.to - this.from));
    this.setWindow(from, from + span);
  }

  pan(slots) { this.setWindow(this.from + slots, this.to + slots); }

  // preset shows the last span slots. Where the data has more detail only from a point
  // (data.fine) and the span starts less than a day before it, it starts there instead: "7 days"
  // then shows all the detail rather than whole days.
  preset(span) {
    let from = this.n - span;
    const fine = this.data?.fine;
    if (fine != null && from < fine && from > fine - 144) from = fine;
    this.setWindow(from, this.n);
  }

  presetShown(span) {
    if (!this.follow) return false;
    const fine = this.data?.fine;
    const from = fine != null && this.n - span < fine && this.n - span > fine - 144 ? fine : Math.max(this.n - span, 0);
    return Math.abs(this.from - from) < 1e-6;
  }

  setHover(slot) {
    if (slot === this.hover) return;
    this.hover = slot;
    this.render();
  }

  // render draws everything on the next frame.
  render() {
    if (this.queued || !this.data) return;
    this.queued = true;
    requestAnimationFrame(() => {
      this.queued = false;
      this.draw();
    });
  }

  draw() {
    const d = this.data;
    const width = Math.min(...this.charts.map((c) => c.plot.clientWidth));
    if (!width) return;
    const plotW = width - PAD.l - PAD.r;
    // Groups of slots: the smallest that leaves each bar at least 3px.
    const span = this.to - this.from;
    const least = this.kind.minGroup ? this.kind.minGroup(d, this.from) : 1;
    const g = this.kind.groups.find((size) => size >= least && span / size <= plotW / 3) || this.kind.groups.at(-1);
    const k = this.kind.align(d, g, this.from);
    let groups = this.kind.groupsFor?.(d, g, this.from, this.to);
    if (groups) groups = groups.map(([s, e]) => [s, Math.min(e, this.n)]);
    else {
      groups = [];
      for (let s = Math.floor((this.from + k) / g) * g - k; s < this.to; s += g) {
        groups.push([Math.max(s, 0), Math.min(s + g, this.n)]);
      }
    }
    this.g = g;
    const hovered = this.hover == null ? -1 : groups.findIndex(([s, e]) => this.hover >= s && this.hover < e);
    for (const c of this.charts) this.drawChart(c, groups, hovered);
    this.drawOverview();

    for (const b of this.spanButtons) {
      b.setAttribute('aria-pressed', String(this.presetShown(Number(b.dataset.span))));
    }
    const shown = [Math.floor(this.from), Math.min(Math.ceil(this.to), this.n)];
    this.info.textContent = `${this.kind.name(d, shown[0], shown[1])} · each bar or point: ${this.kind.groupName[g]}`;
  }

  drawChart(c, groups, hovered) {
    const d = this.data;
    const w = c.plot.clientWidth;
    const h = c.plot.clientHeight;
    const plotW = w - PAD.l - PAD.r;
    const plotH = h - PAD.t - PAD.b;
    const span = this.to - this.from;
    const x = (slot) => PAD.l + ((slot - this.from) / span) * plotW;
    const values = groups.map(([s, e]) => c.value(d, s, e));
    // Split bars show shares: each bar is 100%, split by its parts.
    const stack = c.kind === 'stack';
    const parts = stack ? groups.map(([s, e]) => c.parts(d, s, e)) : null;
    const top = stack ? 100 : niceMax(values, c.min);
    const y = (v) => PAD.t + plotH - Math.min(v / top, 1) * plotH;
    const axis = stack ? (v) => `${Math.round(v)}%` : c.axis || c.format;
    const id = `clip-${c.plot.closest('[data-chart]').dataset.chart}`;

    let svg = `<svg xmlns="${SVG_NS}" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" role="img" aria-label="${esc(c.name)}">`;
    svg += `<defs><clipPath id="${id}"><rect x="${PAD.l}" y="0" width="${plotW}" height="${h}"/></clipPath></defs>`;
    // The grid: the baseline, the middle and the top, labelled on the left.
    for (const f of [0, 0.5, 1]) {
      const yy = (PAD.t + plotH - f * plotH).toFixed(1);
      svg += `<line class="${f ? 'grid' : 'axis'}" x1="${PAD.l}" x2="${w - PAD.r}" y1="${yy}" y2="${yy}"/>`;
      svg += `<text x="${PAD.l - 6}" y="${yy}" text-anchor="end" dominant-baseline="middle">${esc(axis(f * top))}</text>`;
    }
    svg += this.ticks(x, plotW, h);

    svg += `<g clip-path="url(#${id})"${hovered >= 0 ? ' class="hovering"' : ''}>`;
    svg += this.dayLines(x, plotW, h);
    if (stack) {
      groups.forEach(([s, e], j) => {
        const total = values[j];
        if (!total) return;
        const x0 = x(s);
        const x1 = x(e);
        const gap = x1 - x0 > 5 ? 2 : x1 - x0 > 2 ? 1 : 0;
        const bw = Math.max(x1 - x0 - gap, 1);
        let base = PAD.t + plotH;
        parts[j].forEach((n, i) => {
          if (!n) return;
          const hh = (n / total) * plotH;
          base -= hh;
          // The surface between the parts, as between bars.
          const cut = base > PAD.t + 0.5 && hh > 3 ? 1.5 : 0;
          svg += `<rect class="seg s${i}${j === hovered ? ' on' : ''}" x="${(x0 + gap / 2).toFixed(1)}" y="${(base + cut).toFixed(1)}" width="${bw.toFixed(1)}" height="${Math.max(hh - cut, 0.5).toFixed(1)}"/>`;
        });
      });
    } else if (c.kind === 'bars') {
      groups.forEach(([s, e], j) => {
        const v = values[j];
        if (!v) return;
        const x0 = x(s);
        const x1 = x(e);
        const gap = x1 - x0 > 5 ? 2 : x1 - x0 > 2 ? 1 : 0; // the surface between bars
        const bw = Math.max(x1 - x0 - gap, 1);
        const bh = Math.max(v / top * plotH, 1);
        svg += `<rect class="bar${c.className ? ` ${c.className}` : ''}${j === hovered ? ' on' : ''}" x="${(x0 + gap / 2).toFixed(1)}" y="${(PAD.t + plotH - bh).toFixed(1)}" width="${bw.toFixed(1)}" height="${bh.toFixed(1)}" rx="${Math.min(2, bw / 2).toFixed(1)}"/>`;
      });
    } else {
      let path = '';
      groups.forEach(([s, e], j) => {
        const v = values[j];
        if (v == null) return;
        const cx = x((s + e) / 2).toFixed(1);
        const cy = y(v).toFixed(1);
        const joined = j > 0 && values[j - 1] != null;
        path += `${joined ? 'L' : 'M'}${cx} ${cy}`;
        // A point without neighbours would be invisible as a line.
        if (!joined && (j + 1 >= values.length || values[j + 1] == null)) svg += `<circle class="point" cx="${cx}" cy="${cy}" r="2.5"/>`;
      });
      if (path) svg += `<path class="line" d="${path}"/>`;
    }
    if (hovered >= 0) {
      const [s, e] = groups[hovered];
      const cx = x((s + e) / 2).toFixed(1);
      svg += `<line class="cross" x1="${cx}" x2="${cx}" y1="${PAD.t}" y2="${PAD.t + plotH}"/>`;
      if (c.kind === 'line' && values[hovered] != null) svg += `<circle class="marker" cx="${cx}" cy="${y(values[hovered]).toFixed(1)}" r="4"/>`;
    }
    svg += '</g>';
    if (values.every((v) => v == null)) {
      svg += `<text class="hint" x="${PAD.l + plotW / 2}" y="${PAD.t + plotH / 2}" text-anchor="middle">No data in this range</text>`;
    }
    svg += '</svg>';
    c.plot.innerHTML = svg;

    // The value pointed at, or else the latest one shown.
    let j = hovered;
    if (j < 0 && this.kind.busiest) j = values.reduce((best, v, i) => (v > (values[best] ?? 0) ? i : best), -1);
    else if (j < 0) for (j = values.length - 1; j >= 0 && values[j] == null; j--);
    if (j < 0) {
      c.readout.textContent = '';
    } else {
      const [s, e] = groups[j];
      const v = values[j];
      const idle = this.kind.busiest ? 'busiest ' : 'latest ';
      c.readout.innerHTML = `<span class="when">${esc((hovered < 0 ? idle : '') + this.kind.name(d, s, e, this.g))}</span>${esc(v == null ? 'no data' : c.format(v))}`;
    }
    // The legend: each part's colour and name, with its share and count where pointed at
    // (or the latest).
    if (c.legend) {
      c.legend.innerHTML = d.parts.map((p, i) => {
        let numbers = '';
        if (j >= 0 && values[j]) {
          const n = parts[j][i];
          const share = (n / values[j]) * 100;
          numbers = `<span class="legend-num">${share > 0 && share < 1 ? '<1' : Math.round(share)}% · ${count(n)}</span>`;
        }
        return `<li><svg class="swatch" width="10" height="10" aria-hidden="true"><rect class="seg s${i}" width="10" height="10" rx="2"/></svg>${esc(p.value)}${numbers}</li>`;
      }).join('');
    }
  }

  // dayLines marks the day's quarters behind the data: a line at 00:00, 06:00, 12:00 and
  // 18:00, each drawn its own way (see admin.css).
  dayLines(x, plotW, h) {
    const q = this.kind.quarter;
    if (!q || (q / (this.to - this.from)) * plotW < 8) return ''; // too close together to help
    const k = this.kind.align(this.data, q, this.from);
    let out = '';
    for (let i = Math.ceil((this.from + k) / q) * q - k; i <= this.to; i += q) {
      const xx = x(i);
      if (xx < PAD.l || xx > PAD.l + plotW || i < 0 || i > this.n) continue;
      out += `<line class="day-line h${this.kind.hourAt(this.data, i)}" x1="${xx.toFixed(1)}" x2="${xx.toFixed(1)}" y1="${PAD.t}" y2="${h - PAD.b}"/>`;
    }
    return out;
  }

  // ticks labels the x-axis, as often as there's room for: every 10 minutes up to every two
  // days, or every day up to every four weeks.
  ticks(x, plotW, h) {
    const d = this.data;
    const span = this.to - this.from;
    const every = this.kind.ticks.find((t) => (t / span) * plotW >= 64) || this.kind.ticks.at(-1);
    const k = this.kind.align(d, every, this.from);
    let out = '';
    for (let i = Math.ceil((this.from + k) / every) * every - k; i <= this.to; i += every) {
      const xx = x(i);
      if (xx < PAD.l - 0.5 || xx > PAD.l + plotW + 0.5 || i < 0 || i > this.n) continue;
      const anchor = xx < PAD.l + 24 ? 'start' : xx > PAD.l + plotW - 24 ? 'end' : 'middle';
      out += `<line class="axis" x1="${xx.toFixed(1)}" x2="${xx.toFixed(1)}" y1="${h - PAD.b}" y2="${h - PAD.b + 4}"/>`;
      out += `<text x="${xx.toFixed(1)}" y="${h - 5}" text-anchor="${anchor}">${esc(this.kind.tick(d, i, every))}</text>`;
    }
    return out;
  }

  // drawOverview draws all the data small (requests), with the window shown in the charts.
  drawOverview() {
    if (!this.overview) return;
    const w = this.overview.clientWidth;
    const h = this.overview.clientHeight;
    if (!w) return;
    const n = this.n;
    if (!this.overviewBars || this.overviewBars.w !== w) {
      const per = Math.max(this.kind.overviewGroup || 1, Math.ceil(n / w));
      const values = [];
      for (let s = 0; s < n; s += per) values.push(sum(this.series)(this.data, s, Math.min(s + per, n)) || 0);
      const top = Math.max(1, ...values);
      const bw = (per / n) * w;
      let bars = '';
      values.forEach((v, j) => {
        if (!v) return;
        const bh = Math.max((v / top) * (h - 4), 1);
        bars += `<rect class="ov-bar" x="${(j * bw).toFixed(1)}" y="${(h - 2 - bh).toFixed(1)}" width="${Math.max(bw - 0.5, 0.5).toFixed(1)}" height="${bh.toFixed(1)}"/>`;
      });
      this.overviewBars = { w, bars };
    }
    const x0 = (this.from / n) * w;
    const x1 = (this.to / n) * w;
    this.overview.innerHTML = `<svg xmlns="${SVG_NS}" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" aria-hidden="true">`
      + `<rect class="ov-track" width="${w}" height="${h}" rx="6"/>${this.overviewBars.bars}`
      + `<rect class="ov-shade" width="${x0.toFixed(1)}" height="${h}"/>`
      + `<rect class="ov-shade" x="${x1.toFixed(1)}" width="${Math.max(w - x1, 0).toFixed(1)}" height="${h}"/>`
      + `<rect class="ov-window" x="${(x0 + 0.75).toFixed(1)}" y="0.75" width="${Math.max(x1 - x0 - 1.5, 2).toFixed(1)}" height="${h - 1.5}" rx="5"/></svg>`;
  }

  bindPlot(c) {
    const p = c.plot;
    const pointers = new Map(); // pointer id → its last x
    const plotW = () => p.clientWidth - PAD.l - PAD.r;
    const slotAt = (clientX) => {
      const x = clientX - p.getBoundingClientRect().left;
      return this.from + ((x - PAD.l) / plotW()) * (this.to - this.from);
    };
    const inData = (slot) => (slot >= this.from && slot < this.to ? slot : null);

    p.addEventListener('pointerdown', (e) => {
      if (e.button !== 0 || !this.data) return;
      p.setPointerCapture(e.pointerId);
      pointers.set(e.pointerId, e.clientX);
      p.classList.add('dragging');
      if (e.pointerType !== 'mouse') this.setHover(inData(slotAt(e.clientX))); // a tap shows the values there
    });
    p.addEventListener('pointermove', (e) => {
      if (!this.data) return;
      if (!pointers.has(e.pointerId)) {
        if (e.pointerType === 'mouse') this.setHover(inData(slotAt(e.clientX)));
        return;
      }
      const last = pointers.get(e.pointerId);
      pointers.set(e.pointerId, e.clientX);
      if (pointers.size === 1) {
        this.pan((-(e.clientX - last) / plotW()) * (this.to - this.from));
      } else if (pointers.size === 2) {
        // Pinching: zoom by how much the fingers moved apart, around the point between them.
        const other = [...pointers].find(([id]) => id !== e.pointerId)[1];
        const before = Math.abs(last - other);
        const after = Math.abs(e.clientX - other);
        if (before > 8 && after > 8) this.zoom(before / after, slotAt((e.clientX + other) / 2));
      }
    });
    const up = (e) => {
      pointers.delete(e.pointerId);
      if (!pointers.size) p.classList.remove('dragging');
    };
    p.addEventListener('pointerup', up);
    p.addEventListener('pointercancel', up);
    p.addEventListener('pointerleave', (e) => {
      if (e.pointerType === 'mouse' && !pointers.size) this.setHover(null);
    });
    p.addEventListener('wheel', (e) => {
      if (!this.data) return;
      if (e.ctrlKey || e.metaKey) { // also a pinch on a trackpad, in Chrome and Firefox
        e.preventDefault();
        this.zoom(Math.exp(e.deltaY * 0.005), slotAt(e.clientX));
      } else if (Math.abs(e.deltaX) > Math.abs(e.deltaY)) {
        e.preventDefault();
        this.pan((e.deltaX / plotW()) * (this.to - this.from));
      }
    }, { passive: false });
    // Safari reports a pinch on a trackpad as a gesture. (On a touch screen it does too, but
    // there the pointers above handle it.)
    let scale = 1;
    p.addEventListener('gesturestart', (e) => { e.preventDefault(); scale = 1; });
    p.addEventListener('gesturechange', (e) => {
      e.preventDefault();
      if (pointers.size || !this.data) return;
      this.zoom(scale / e.scale, slotAt(e.clientX));
      scale = e.scale;
    });
    p.addEventListener('dblclick', (e) => this.zoom(e.shiftKey ? 2 : 0.5, slotAt(e.clientX)));
    p.addEventListener('keydown', (e) => {
      const span = this.to - this.from;
      const step = {
        ArrowLeft: () => this.pan(-span / 8), ArrowRight: () => this.pan(span / 8),
        '+': () => this.zoom(0.5, this.from + span / 2), '=': () => this.zoom(0.5, this.from + span / 2),
        '-': () => this.zoom(2, this.from + span / 2),
      }[e.key];
      if (step && this.data) {
        e.preventDefault();
        step();
      }
    });
  }

  // In the overview, dragging the window scrolls it; pressing outside it moves it there first.
  bindOverview() {
    const o = this.overview;
    if (!o) return;
    let grab = null; // where in the window it was grabbed, in slots
    const slotAt = (clientX) => ((clientX - o.getBoundingClientRect().left) / o.clientWidth) * this.n;
    o.addEventListener('pointerdown', (e) => {
      if (e.button !== 0 || !this.data) return;
      o.setPointerCapture(e.pointerId);
      o.classList.add('dragging');
      const slot = slotAt(e.clientX);
      const span = this.to - this.from;
      grab = slot >= this.from && slot <= this.to ? slot - this.from : span / 2;
      this.setWindow(slot - grab, slot - grab + span);
    });
    o.addEventListener('pointermove', (e) => {
      if (grab == null) return;
      const span = this.to - this.from;
      const from = slotAt(e.clientX) - grab;
      this.setWindow(from, from + span);
    });
    const up = () => { grab = null; o.classList.remove('dragging'); };
    o.addEventListener('pointerup', up);
    o.addEventListener('pointercancel', up);
  }
}

const WEEKDAYS = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];
const few = (v) => (v < 10 ? String(+v.toFixed(1)) : count(Math.round(v)));
const dayMonth = (date) => `${date.slice(8)}.${date.slice(5, 7)}.`; // from YYYY-MM-DD

// The two charts with a bar for each weekday: the average browsers (weekdays in admin.go), and
// this week's (week in admin.go). idle picks the bar the readout names while none is pointed at.
const WEEKDAY_CHARTS = {
  average: {
    label: 'Average browsers',
    value: (d) => d.average,
    idle: (days) => days.reduce((best, d, i) => (d.average != null && (best < 0 || d.average > days[best].average) ? i : best), -1),
    idleWord: 'busiest ',
    name: (d, weekday) => weekday,
    text: (d) => (d.days.length ? `${few(d.average)} · ${d.days.length} ${d.days.length === 1 ? 'day' : 'days'}` : 'no data'),
    // Below the chart: the days behind the average.
    list: (d) => d.days.map((day) => `<li>${esc(dayMonth(day.date))}<span class="legend-num">${esc(count(day.reports))}</span></li>`).join(''),
  },
  week: {
    label: 'Browsers this week',
    value: (d) => d.reports,
    old: (d) => !d.current,
    idle: (days) => days.findLastIndex((d) => d.current && d.reports != null),
    idleWord: 'latest ',
    name: (d, weekday) => `${weekday} ${dayMonth(d.date)}${d.current ? '' : ' last week'}`,
    text: (d) => (d.reports == null ? 'no data' : count(d.reports)),
  },
};

// WeekdayChart draws one of them: seven bars, Monday to Sunday.
class WeekdayChart {
  constructor(root, kind) {
    this.kind = kind;
    this.plot = root.querySelector('.plot');
    this.readout = root.querySelector('.readout');
    this.list = root.querySelector('.legend');
    this.data = null;
    this.hover = -1; // the weekday pointed at, 0 = Monday, or -1
    const p = this.plot;
    const point = (e) => {
      const x = e.clientX - p.getBoundingClientRect().left - PAD.l;
      const i = Math.floor((x / (p.clientWidth - PAD.l - PAD.r)) * 7);
      this.setHover(i >= 0 && i < 7 ? i : -1);
    };
    p.addEventListener('pointerdown', point);
    p.addEventListener('pointermove', point);
    p.addEventListener('pointerleave', (e) => { if (e.pointerType === 'mouse') this.setHover(-1); });
    p.addEventListener('blur', () => this.setHover(-1));
    p.addEventListener('keydown', (e) => {
      const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
      if (!step) return;
      e.preventDefault();
      this.setHover(this.hover < 0 ? (step > 0 ? 0 : 6) : Math.min(Math.max(this.hover + step, 0), 6));
    });
    new ResizeObserver(() => this.draw()).observe(p);
  }

  // setData takes the seven days and the top of the scale, which both charts share.
  setData(days, top) {
    this.data = days;
    this.top = top;
    this.draw();
  }

  setHover(i) {
    if (i === this.hover) return;
    this.hover = i;
    this.draw();
  }

  draw() {
    const w = this.plot.clientWidth;
    const h = this.plot.clientHeight;
    if (!this.data || !w) return;
    const { kind, data, top } = this;
    const values = data.map(kind.value);
    const plotW = w - PAD.l - PAD.r;
    const bottom = h - PAD.b;
    const plotH = bottom - PAD.t;
    const column = plotW / 7;
    const bw = Math.min(column - 8, 44);

    const summary = data.map((d, i) => `${kind.name(d, WEEKDAYS[i])} ${values[i] == null ? 'no data' : few(values[i])}`).join(', ');
    let svg = `<svg xmlns="${SVG_NS}" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" role="img" aria-label="${esc(`${kind.label}: ${summary}`)}">`;
    for (const f of [0, 0.5, 1]) {
      const y = (bottom - f * plotH).toFixed(1);
      svg += `<line class="${f ? 'grid' : 'axis'}" x1="${PAD.l}" x2="${w - PAD.r}" y1="${y}" y2="${y}"/>`;
      svg += `<text x="${PAD.l - 6}" y="${y}" text-anchor="end" dominant-baseline="middle">${esc(few(f * top))}</text>`;
    }
    svg += `<g${this.hover >= 0 ? ' class="hovering"' : ''}>`;
    values.forEach((v, i) => {
      const x = PAD.l + (i + 0.5) * column;
      svg += `<text x="${x.toFixed(1)}" y="${h - 5}" text-anchor="middle">${WEEKDAYS[i].slice(0, 3)}</text>`;
      if (v == null) return;
      const old = kind.old?.(data[i]) ? ' old' : '';
      const bh = v ? Math.max((v / top) * plotH, 1) : 0;
      svg += `<rect class="bar${old}${i === this.hover ? ' on' : ''}" x="${(x - bw / 2).toFixed(1)}" y="${(bottom - bh).toFixed(1)}" width="${bw.toFixed(1)}" height="${bh.toFixed(1)}" rx="2"/>`;
      svg += `<text class="value${old}" x="${x.toFixed(1)}" y="${(bottom - bh - 5).toFixed(1)}" text-anchor="middle">${esc(few(v))}</text>`;
    });
    svg += '</g>';
    if (values.every((v) => v == null)) svg += `<text class="hint" x="${PAD.l + plotW / 2}" y="${PAD.t + plotH / 2}" text-anchor="middle">No full day with statistics yet</text>`;
    this.plot.innerHTML = `${svg}</svg>`;

    const i = this.hover < 0 ? kind.idle(data) : this.hover;
    this.readout.innerHTML = i < 0 ? '' : `<span class="when">${this.hover < 0 ? kind.idleWord : ''}${esc(kind.name(data[i], WEEKDAYS[i]))}</span>${esc(kind.text(data[i]))}`;
    if (kind.list) this.list.innerHTML = i < 0 ? '' : kind.list(data[i]);
  }
}

// markSections marks the sidebar's link to the section being read: the last one whose start has
// passed the top of the screen, or the one just clicked while it is in sight (the last sections
// can't scroll up to the top: the page ends). On narrow screens, where the links are a row, it
// scrolls the row to keep that link in sight.
function markSections() {
  const links = [...document.querySelectorAll('.side a')];
  const targets = links.map((a) => document.getElementById(a.hash.slice(1)));
  let current = -1;
  let clicked = null;
  links.forEach((a, i) => a.addEventListener('click', () => { clicked = i; requestAnimationFrame(mark); }));
  function mark() {
    let now = 0;
    // A link stops at its target's scroll margin, below what is pinned: passed a little before.
    targets.forEach((t, i) => { if (t && t.getBoundingClientRect().top < parseFloat(getComputedStyle(t).scrollMarginTop) + 40) now = i; });
    if (clicked != null) {
      const top = targets[clicked].getBoundingClientRect().top;
      if (top > -20 && top < innerHeight) now = clicked;
      else clicked = null;
    }
    if (now === current) return;
    links[current]?.removeAttribute('aria-current');
    current = now;
    links[current].setAttribute('aria-current', 'location');
    const side = links[current].parentElement;
    if (side.scrollWidth > side.clientWidth) {
      side.scrollTo({ left: links[current].offsetLeft - side.clientWidth / 3, behavior: 'smooth' });
    }
  }
  let queued = false;
  addEventListener('scroll', () => {
    if (queued) return;
    queued = true;
    requestAnimationFrame(() => { queued = false; mark(); });
  }, { passive: true });
  mark();
}

// pickFeature makes the rows of the usage table choose what the chart beside it shows: a
// row's field, with each day's reports split by its values. The first field is shown until
// another is chosen.
function pickFeature(timeline) {
  const table = document.getElementById('live-shares'); // its rows are replaced by swap
  const rows = () => [...table.querySelectorAll('tr[data-key]')];
  const title = timeline.root.querySelector('.chart-title');
  let field;
  timeline.pick = (f) => {
    const parts = (f.values[field] || []).map((value) => ({ value, counts: f.counts[`${field}=${value}`] || [] }));
    // A day's total is its reports with any of the values: null where nothing was recorded.
    const total = f.reports.map((_, i) => (parts.some((p) => p.counts[i] != null) ? parts.reduce((n, p) => n + (p.counts[i] ?? 0), 0) : null));
    return { start: f.start, total, parts };
  };
  const mark = () => {
    for (const r of rows()) r.toggleAttribute('aria-current', r.dataset.field === field);
  };
  const choose = (row, shown = true) => {
    field = row.dataset.field;
    mark();
    title.textContent = row.dataset.label;
    timeline.charts[0].name = row.dataset.label;
    if (timeline.raw) timeline.setData(timeline.pick(timeline.raw));
    // On narrow screens the chart is above the table: bring it into view.
    const r = timeline.root.getBoundingClientRect();
    if (shown && (r.top < 0 || r.bottom > window.innerHeight)) timeline.root.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };
  table.addEventListener('click', (e) => {
    const row = e.target.closest('tr[data-key]');
    if (row) choose(row);
  });
  table.addEventListener('keydown', (e) => {
    const row = e.target.closest('tr[data-key]');
    if (!row || (e.key !== 'Enter' && e.key !== ' ')) return;
    e.preventDefault();
    choose(row);
  });
  table.addEventListener('swapped', mark);
  choose(rows()[0], false);
}

// showRefreshes makes the table of refreshes work: a click on a refresh opens the strip of its
// menu pages (and closes the one open before), pointing at a cell of the strip names the page
// and its result, and the arrows below the table show newer or older refreshes.
function showRefreshes() {
  const root = document.getElementById('refreshes');
  let opened = null; // the id of the refresh that is open

  const point = (strip, cell) => {
    for (const c of strip.children) c.classList.toggle('on', c === cell);
    const readout = strip.nextElementSibling;
    if (!cell) {
      readout.textContent = 'Point at a cell to see which menu page it is.';
      return;
    }
    const name = document.createElement('strong');
    name.textContent = cell.dataset.name;
    const result = document.createElement('span');
    if (cell.dataset.status) result.className = `status ${cell.dataset.status}`;
    result.textContent = cell.dataset.text;
    readout.replaceChildren(name, result);
  };
  const open = (row, on) => {
    row.classList.toggle('open', on);
    row.querySelector('button').setAttribute('aria-expanded', on);
    row.nextElementSibling.hidden = !on;
    opened = on ? row.dataset.id : null;
    if (on) point(row.nextElementSibling.querySelector('.strip'), null);
  };

  let loading = false;
  async function turn(link) {
    if (loading) return;
    loading = true;
    try {
      const response = await fetch(link.href, { cache: 'no-store', credentials: 'same-origin' });
      if (!response.ok) throw new Error(response.status);
      const page = new DOMParser().parseFromString(await response.text(), 'text/html');
      if (!page.getElementById('refreshes')) throw new Error('not the admin page');
      opened = null;
      swap('#refreshes', page);
      // The arrow just used is a new one now, or gone on the last page.
      (root.querySelector(`.pager [data-to="${link.dataset.to}"]`) || root.querySelector('.pager a'))?.focus({ preventScroll: true });
    } catch {
      location.href = link.href; // e.g. the Cloudflare Access login ran out: this asks for it
    } finally {
      loading = false;
    }
  }

  // The page updating itself keeps the open refresh open.
  root.addEventListener('swapped', () => {
    const row = [...root.querySelectorAll('tr.run')].find((r) => r.dataset.id === opened);
    if (row) open(row, true);
  });
  root.addEventListener('click', (e) => {
    const link = e.target.closest('.pager a');
    if (link) {
      if (e.metaKey || e.ctrlKey || e.shiftKey) return; // a new tab or window
      e.preventDefault();
      turn(link);
      return;
    }
    const cell = e.target.closest('.cell');
    if (cell) point(cell.parentElement, cell); // a tap
    const row = e.target.closest('tr.run');
    if (!row) return;
    const on = !row.classList.contains('open');
    for (const other of root.querySelectorAll('tr.run.open')) open(other, false);
    if (on) open(row, true);
  });
  root.addEventListener('pointerover', (e) => {
    const cell = e.target.closest('.cell');
    if (cell) point(cell.parentElement, cell);
  });
  root.addEventListener('pointerout', (e) => {
    // A finger lifted keeps what it tapped.
    const strip = e.target.closest('.strip');
    if (strip && e.pointerType === 'mouse' && !strip.contains(e.relatedTarget)) point(strip, null);
  });
  root.addEventListener('focusin', (e) => {
    const cell = e.target.closest('.cell');
    if (cell) point(cell.parentElement, cell);
  });
  root.addEventListener('keydown', (e) => {
    const cell = e.target.closest('.cell');
    const next = cell && { ArrowRight: cell.nextElementSibling, ArrowLeft: cell.previousElementSibling }[e.key];
    if (!next) return;
    e.preventDefault();
    cell.tabIndex = -1;
    next.tabIndex = 0;
    next.focus();
  });
}

// The parts of the page that show what the server knows; the rest never changes, or is drawn from
// the charts' data. The headings stay: markSections knows them.
const MANAGE = ['#live-fetch', '#live-retry'];
const LIVE = ['.side a[href="#health"]', '#part-health', '#live-status', '#live-logs', '#refreshes', '#live-photos', '#live-days', '#live-now', '#live-shares', '.page-meta', ...MANAGE];
const written = new Map(); // by part: its HTML as the server wrote it, without what was opened or marked since
const answered = new Map(); // by part: the number of the latest update shown in it
let updates = 0;
let managing = false; // a fetch under Manage is on: its buttons say so

// swap replaces a part of the page with the one of a page just fetched, and tells the part with
// a "swapped" event. What was open, scrolled and focused in it stays so.
function swap(selector, page) {
  const part = document.querySelector(selector);
  const next = page.querySelector(selector);
  if (!part || !next) return;
  written.set(selector, next.innerHTML);
  const open = new Map([...part.querySelectorAll('details[open]')].map((d) => [d.dataset.id, d.querySelector('ul')?.scrollTop]));
  const scrolled = [part, ...part.querySelectorAll('.scroll')].map((el) => el.scrollLeft);
  // The same element in the new part: of the same row, with the same data attributes.
  const key = (el) => [el.tagName, el.closest('[data-id]')?.dataset.id, JSON.stringify(el.dataset)].join(' ');
  const focused = part.contains(document.activeElement) ? document.activeElement : null;

  part.replaceChildren(...next.childNodes);

  for (const d of part.querySelectorAll('details')) {
    if (!open.has(d.dataset.id)) continue;
    d.open = true;
    if (open.get(d.dataset.id)) d.querySelector('ul').scrollTop = open.get(d.dataset.id);
  }
  part.dispatchEvent(new Event('swapped'));
  [part, ...part.querySelectorAll('.scroll')].forEach((el, i) => { if (scrolled[i]) el.scrollLeft = scrolled[i]; });
  if (focused) [...part.querySelectorAll(focused.tagName)].find((el) => key(el) === key(focused))?.focus({ preventScroll: true });
}

// update fetches the page again and shows what changed. done is set once a fetch under Manage is
// over: its parts are then replaced in any case, as their buttons still say it is on.
async function update(done = false) {
  const number = ++updates;
  const shownPage = () => document.querySelector('#refreshes .pager')?.dataset.page || '1';
  const refreshes = shownPage();
  const response = await fetch(`/admin?refreshes=${refreshes}`, { cache: 'no-store', credentials: 'same-origin' });
  if (!response.ok) throw new Error(response.status);
  const arrived = Date.now();
  const page = new DOMParser().parseFromString(await response.text(), 'text/html');
  if (!page.getElementById('live-status')) throw new Error('not the admin page');
  setClock(page, arrived);
  for (const selector of LIVE) {
    if (answered.get(selector) > number) continue; // a later update was faster
    if (selector === '#refreshes' && shownPage() !== refreshes) continue; // turned meanwhile
    const manage = MANAGE.includes(selector);
    if (manage && managing && !done) continue;
    answered.set(selector, number);
    if ((manage && done) || page.querySelector(selector)?.innerHTML !== written.get(selector)) swap(selector, page);
  }
}

// The clock shows the server's time, whatever this device's says: ahead is by how many
// milliseconds the server's is ahead, measured anew with every update.
let ahead = 0;
function setClock(page, arrived) {
  ahead = Number(page.getElementById('clock').dataset.now) - arrived;
}
function runClock() {
  const clock = document.getElementById('clock');
  const tick = () => {
    const now = Date.now() + ahead;
    clock.textContent = clockText.format(now);
    setTimeout(tick, 1000 - (now % 1000));
  };
  tick();
}

// manage makes the buttons under Manage work: a click starts the fetch on the server, and once
// nothing is running any more, the parts of the page that show its results are replaced. It
// returns a function that looks whether a refresh is running, however it started.
function manage() {
  const root = document.getElementById('manage');
  const status = root.querySelector('.manage-status');
  let asked = null; // the button clicked last: { what, target, name }
  let watching = false;

  const setBusy = (state) => {
    for (const b of root.querySelectorAll('button[data-do]')) b.disabled = state[b.dataset.do] || 'off' in b.dataset;
  };
  // outcome says how what was asked for went, from the page's new contents.
  const outcome = (asked) => {
    if (!asked) return '';
    const left = root.querySelectorAll(asked.what === 'photos' ? 'tr[data-photo]' : 'tr[data-failed]');
    const row = [...root.querySelectorAll('tr[data-row]')].find((r) => asked.what === 'refresh' && r.dataset.row === asked.target);
    if (row) return `${asked.name}: ${row.querySelector('.result').textContent}`;
    return left.length ? `Done: ${left.length} still failing` : 'Done: nothing is failing';
  };
  // watch waits until nothing is running, then shows the results.
  async function watch() {
    if (watching) return;
    watching = true;
    managing = true;
    try {
      let waited = false;
      for (;;) {
        const response = await fetch('/admin/manage.json', { cache: 'no-store', credentials: 'same-origin' });
        if (!response.ok) throw new Error(response.status);
        const state = await response.json();
        setBusy(state);
        if (!state.refresh && !state.photos) break;
        waited = true;
        status.textContent = asked ? `Fetching ${asked.name}…` : 'A refresh is running…';
        await new Promise((resolve) => setTimeout(resolve, 700));
      }
      const done = asked;
      if (!waited && !done) return;
      await update(true);
      status.textContent = outcome(done);
      if (done && document.activeElement === document.body) {
        [...root.querySelectorAll('button[data-do]')].find((b) => b.dataset.do === done.what && b.dataset.target === done.target)?.focus({ preventScroll: true });
      }
      if (asked === done) asked = null;
    } catch {
      status.textContent = 'The server did not answer: reload the page';
      asked = null;
    } finally {
      watching = false;
      managing = false;
    }
    if (asked) watch(); // clicked while the results came in
  }

  root.addEventListener('click', async (e) => {
    const button = e.target.closest('button[data-do]');
    if (!button || button.disabled) return;
    const { do: what, target } = button.dataset;
    const row = button.closest('tr');
    const name = row ? row.cells[0].textContent : target === 'all' && what === 'refresh' ? 'everything' : 'all failed';
    const text = button.textContent;
    managing = true;
    setBusy({ [what]: true });
    button.textContent = 'Fetching…';
    try {
      const response = await fetch(`/admin/${what}`, { method: 'POST', body: new URLSearchParams({ target }), credentials: 'same-origin' });
      // 409: something else is running already, or what was failing isn't any more. 429: too
      // many fetches in a short time.
      if (!response.ok && response.status !== 409 && response.status !== 429) throw new Error(response.status);
      asked = response.ok ? { what, target, name } : null;
      if (!response.ok) button.textContent = text;
      status.textContent = response.ok ? `Fetching ${name}…` : `Not started: ${(await response.text()).trim()}`;
    } catch {
      button.textContent = text;
      status.textContent = 'The server did not answer: reload the page';
      setBusy({});
      managing = watching;
      return;
    }
    watch();
  });
  watch(); // a refresh may be running already
  return watch;
}

// acknowledge makes the button under Status work: the warnings and errors up to when the page was
// made count as seen, so Health turns green unless something fails right now. note is the line at
// the top that says when something went wrong.
function acknowledge(note) {
  document.getElementById('live-status').addEventListener('click', async (e) => {
    const button = e.target.closest('button[data-do="ack"]');
    if (!button || button.disabled) return;
    button.disabled = true;
    try {
      const target = button.closest('[data-until]').dataset.until;
      const response = await fetch('/admin/ack', { method: 'POST', body: new URLSearchParams({ target }), credentials: 'same-origin' });
      if (!response.ok) throw new Error(response.status);
      await update();
      note.textContent = '';
    } catch {
      button.disabled = false;
      note.textContent = 'Not acknowledged, as the server did not answer: reload the page';
    }
  });
}

document.addEventListener('DOMContentLoaded', () => {
  for (const selector of LIVE) written.set(selector, document.querySelector(selector).innerHTML);
  const loaded = performance.getEntriesByType('navigation')[0]?.responseStart;
  setClock(document, loaded ? performance.timeOrigin + loaded : Date.now());
  runClock();
  markSections();
  showRefreshes();
  const watch = manage();
  const timelines = [...document.querySelectorAll('[data-timeline]')].map((el) => new Timeline(el));
  pickFeature(timelines.find((t) => t.root.dataset.source === 'features'));
  const average = new WeekdayChart(document.getElementById('weekday-average'), WEEKDAY_CHARTS.average);
  const week = new WeekdayChart(document.getElementById('this-week'), WEEKDAY_CHARTS.week);
  const note = document.querySelector('.live-note');
  acknowledge(note);

  async function loadCharts() {
    const response = await fetch('/admin/data.json', { cache: 'no-store', credentials: 'same-origin' });
    if (!response.ok) throw new Error(response.status);
    const data = await response.json();
    for (const t of timelines) {
      t.raw = data[t.root.dataset.source || t.root.dataset.timeline];
      t.setData(t.pick ? t.pick(t.raw) : t.raw);
    }
    // One scale for both, with room for the number above the highest bar.
    const top = niceMax([...data.weekdays.map((d) => d.average), ...data.week.map((d) => d.reports)].map((v) => v * 1.1), 5);
    average.setData(data.weekdays, top);
    week.setData(data.week, top);
  }

  // load updates everything. Where that fails, e.g. as the Cloudflare Access login ran out, the
  // page says so at its top and beside the charts.
  let started = 0; // when the latest load began
  let updated = Date.now() + ahead; // the server's time at the latest that went well
  async function load(page = true) {
    started = Date.now();
    const [charts, parts] = await Promise.allSettled([loadCharts(), page && update()]);
    const failed = charts.status === 'rejected' || parts.status === 'rejected';
    if (!failed) updated = Date.now() + ahead;
    const since = `Not updated since ${timeText(local(updated / 1000))}`;
    note.innerHTML = failed ? `${since}: <a href="/admin">load the page again</a>` : '';
    if (charts.status === 'rejected') for (const t of timelines) t.info.textContent = `${since}: load the page again`;
    if (page && parts.status === 'fulfilled') watch(); // a refresh may have started by itself
  }
  load(false); // the page itself is new
  setInterval(load, REFRESH);
  // A phone stops timers while the page is out of sight: catch up once it is back.
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden && Date.now() - started >= REFRESH) load();
  });
});
