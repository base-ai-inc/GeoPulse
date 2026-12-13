// GeoView dashboard: activity charts (Chart.js), the YouTube geo world map
// (d3-geo + world-atlas) and the drill-down drawer opened from the status grid.
(function () {
  'use strict';

  const $ = (sel, root) => (root || document).querySelector(sel);
  const css = (el, name) => getComputedStyle(el).getPropertyValue(name).trim();

  async function getJSON(url) {
    const res = await fetch(url, { headers: { Accept: 'application/json' }, credentials: url.startsWith('/') ? 'same-origin' : 'omit' });
    if (res.status === 401) { window.location.href = '/login'; throw new Error('signed out'); }
    if (!res.ok) throw new Error(url + ': HTTP ' + res.status);
    return res.json();
  }

  // ---------- colours ----------
  // Region colours follow the region, not its rank: a region keeps its slot for
  // the life of the page, whatever the time range shows.
  const SLOTS = 8;
  const slotOf = new Map([['central', 0]]);
  function regionSlot(region) {
    if (!slotOf.has(region)) slotOf.set(region, slotOf.size);
    return slotOf.get(region);
  }
  function palette(root) {
    const p = { series: [] };
    for (let i = 1; i <= SLOTS; i++) p.series.push(css(root, '--series-' + i));
    ['ink', 'ink-2', 'gridline', 'axis', 'chart-surface', 'other', 'st-good', 'st-warning', 'st-critical',
      'map-available', 'map-blocked', 'map-unknown', 'map-stroke'].forEach((k) => { p[k] = css(root, '--' + k); });
    return p;
  }

  // ---------- charts ----------
  const charts = {};
  let chartData = null;

  function bucketLabel(unix, step) {
    const d = new Date(unix * 1000);
    if (step === 'day') return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
    if (step === '6h') return d.toLocaleDateString(undefined, { weekday: 'short' }) + ' ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
    return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
  }

  // Past eight regions, the ones with the fewest checks fold into "Other".
  function foldRegions(d) {
    d.regions.forEach(regionSlot);
    const total = (r) => d.checks[r].reduce((a, b) => a + b, 0);
    let shown = d.regions.slice();
    let other = [];
    if (shown.length > SLOTS) {
      const keep = new Set(shown.slice().sort((a, b) => total(b) - total(a)).slice(0, SLOTS - 1));
      shown = d.regions.filter((r) => keep.has(r));
      other = d.regions.filter((r) => !keep.has(r));
    }
    return { shown, other };
  }

  function sumSeries(d, field, regions) {
    const out = new Array(d.buckets.length).fill(0);
    regions.forEach((r) => d[field][r].forEach((v, i) => { out[i] += v; }));
    return out;
  }

  function baseOptions(p, yTitle) {
    return {
      responsive: true, maintainAspectRatio: false, animation: false,
      interaction: { mode: 'index', intersect: false },
      plugins: {
        legend: { position: 'bottom', labels: { color: p['ink-2'], boxWidth: 10, boxHeight: 10, useBorderRadius: true, borderRadius: 2 } },
        tooltip: { itemSort: (a, b) => b.raw - a.raw },
      },
      scales: {
        x: { stacked: true, ticks: { color: p['ink-2'], maxRotation: 0, autoSkipPadding: 12 }, grid: { display: false }, border: { color: p.axis } },
        y: { stacked: true, beginAtZero: true, ticks: { color: p['ink-2'], precision: 0 }, grid: { color: p.gridline }, border: { display: false },
          title: { display: !!yTitle, text: yTitle, color: p['ink-2'] } },
      },
    };
  }

  function barDatasets(d, field, p, fold) {
    const sets = fold.shown.map((r) => ({
      label: r, data: d[field][r],
      backgroundColor: p.series[regionSlot(r) % SLOTS],
      borderColor: p['chart-surface'], borderWidth: 1, borderRadius: 2, maxBarThickness: 28,
    }));
    if (fold.other.length) {
      sets.push({ label: 'Other (' + fold.other.length + ')', data: sumSeries(d, field, fold.other),
        backgroundColor: p.other, borderColor: p['chart-surface'], borderWidth: 1, borderRadius: 2, maxBarThickness: 28 });
    }
    return sets;
  }

  function drawCharts() {
    const root = $('#charts');
    if (!root || !chartData || !window.Chart) return;
    const d = chartData;
    const p = palette(root);
    const labels = d.buckets.map((b) => bucketLabel(b, d.step));
    const fold = foldRegions(d);
    Object.values(charts).forEach((c) => c.destroy());

    charts.checks = new window.Chart($('#chart-checks'), {
      type: 'bar', data: { labels, datasets: barDatasets(d, 'checks', p, fold) }, options: baseOptions(p, 'checks'),
    });
    charts.failures = new window.Chart($('#chart-failures'), {
      type: 'bar', data: { labels, datasets: barDatasets(d, 'failures', p, fold) }, options: baseOptions(p, 'failures'),
    });

    // Percentiles can't be summed, so latency shows only the named regions.
    const lat = [];
    fold.shown.forEach((r) => {
      if (!d.p50[r] || !d.p50[r].some((v) => v != null)) return;
      const color = p.series[regionSlot(r) % SLOTS];
      lat.push({ label: r + ' p50', region: r, data: d.p50[r], borderColor: color, backgroundColor: color, borderWidth: 2, pointRadius: 0, pointHoverRadius: 4, spanGaps: true, tension: 0 });
      lat.push({ label: r + ' p95', region: r, data: d.p95[r], borderColor: color, backgroundColor: color, borderWidth: 2, borderDash: [5, 4], pointRadius: 0, pointHoverRadius: 4, spanGaps: true, tension: 0 });
    });
    const latOpts = baseOptions(p, 'ms');
    latOpts.scales.x.stacked = false;
    latOpts.scales.y.stacked = false;
    latOpts.scales.y.ticks.precision = undefined;
    latOpts.plugins.legend.labels.filter = (item, data) => /p50$/.test(data.datasets[item.datasetIndex].label);
    latOpts.plugins.legend.labels.generateLabels = (chart) => window.Chart.defaults.plugins.legend.labels.generateLabels(chart)
      .map((l) => Object.assign(l, { text: l.text.replace(/ p50$/, ''), lineDash: [] }));
    latOpts.plugins.tooltip.callbacks = { label: (c) => c.raw == null ? null : ' ' + c.dataset.label + ': ' + c.raw + ' ms' };
    charts.latency = new window.Chart($('#chart-latency'), { type: 'line', data: { labels, datasets: lat }, options: latOpts });

    const note = $('[data-charts-note]');
    note.textContent = d.total === 0 ? 'No checks in this time range yet.'
      : d.total + ' checks in range' + (fold.other.length ? '; ' + fold.other.length + ' quieter regions grouped as “Other”' : '') +
        (d.capped ? ' (only the newest ' + d.total + ' are charted)' : '') + '.';
    drawChartTable(d, labels);
  }

  function drawChartTable(d, labels) {
    const box = $('[data-charts-table]');
    const table = document.createElement('table');
    table.className = 'table compact';
    table.innerHTML = '<thead><tr><th>Time</th><th>Region</th><th>Checks</th><th>Failures</th><th>p50 ms</th><th>p95 ms</th></tr></thead>';
    const body = document.createElement('tbody');
    d.buckets.forEach((_, i) => {
      d.regions.forEach((r) => {
        if (!d.checks[r][i]) return;
        const tr = document.createElement('tr');
        [labels[i], r, d.checks[r][i], d.failures[r][i], d.p50[r] && d.p50[r][i], d.p95[r] && d.p95[r][i]]
          .forEach((v) => { const td = document.createElement('td'); td.textContent = v == null ? '—' : String(v); tr.appendChild(td); });
        body.appendChild(tr);
      });
    });
    if (!body.children.length) body.innerHTML = '<tr><td colspan="6" class="muted">No checks in this time range yet.</td></tr>';
    table.appendChild(body);
    box.replaceChildren(table);
  }

  async function loadCharts() {
    const sel = $('[data-charts-hours]');
    try {
      chartData = await getJSON('/api/charts?hours=' + encodeURIComponent(sel ? sel.value : '24'));
      drawCharts();
    } catch (err) {
      console.error('charts', err);
      const note = $('[data-charts-note]');
      if (note) note.textContent = 'Could not load the charts: ' + err.message;
    }
  }

  // ---------- world map ----------
  const map = { ready: null, features: [], path: null, projection: null, geo: null };
  const ATLAS = 'https://cdn.jsdelivr.net/npm/world-atlas@2.0.2/countries-110m.json';
  const CODES = 'https://cdn.jsdelivr.net/npm/i18n-iso-countries@7.13.0/codes.json';

  function loadAtlas() {
    if (!map.ready) {
      map.ready = Promise.all([getJSON(ATLAS), getJSON(CODES)]).then(([world, codes]) => {
        const alpha2 = new Map(codes.map((c) => [String(c[2]), c[0]])); // ISO numeric -> alpha-2
        map.features = window.topojson.feature(world, world.objects.countries).features
          .filter((f) => f.id !== '010') // Antarctica
          .map((f) => Object.assign(f, { code: alpha2.get(String(f.id)) || '' }));
        const svg = $('[data-map]');
        svg.setAttribute('viewBox', '0 0 960 470');
        map.projection = window.d3.geoNaturalEarth1().fitExtent([[4, 4], [956, 466]], { type: 'FeatureCollection', features: map.features });
        map.path = window.d3.geoPath(map.projection);
        const ns = 'http://www.w3.org/2000/svg';
        const g = document.createElementNS(ns, 'g');
        map.features.forEach((f) => {
          const el = document.createElementNS(ns, 'path');
          el.setAttribute('d', map.path(f) || '');
          el.dataset.code = f.code;
          el.dataset.name = f.properties.name;
          el.setAttribute('class', 'country');
          f.el = el;
          g.appendChild(el);
        });
        const marks = document.createElementNS(ns, 'g');
        marks.setAttribute('class', 'marks');
        svg.replaceChildren(g, marks);
        map.marks = marks;
        bindTips(svg);
      });
    }
    return map.ready;
  }

  function checkedByCountry() {
    const by = new Map();
    ((map.geo && map.geo.checked) || []).forEach((c) => {
      if (!by.has(c.country)) by.set(c.country, []);
      by.get(c.country).push(c);
    });
    return by;
  }

  function colourMap() {
    const root = $('#geo-map');
    if (!root || !map.features.length) return;
    const p = palette(root);
    const geo = map.geo;
    const status = new Map(((geo && geo.countries) || []).map((c) => [c.code, c]));
    map.features.forEach((f) => {
      const c = status.get(f.code);
      f.el.setAttribute('fill', !geo || !geo.has_geo || !c ? p['map-unknown'] : c.available ? p['map-available'] : p['map-blocked']);
      f.el.setAttribute('stroke', p['map-stroke']);
    });
    // A dot per country something was actually checked from (agent or VPN).
    const ns = 'http://www.w3.org/2000/svg';
    const dots = [];
    checkedByCountry().forEach((list, code) => {
      const f = map.features.find((x) => x.code === code);
      if (!f) return;
      const [x, y] = map.projection(window.d3.geoCentroid(f));
      const bad = list.some((c) => c.status === 'fail' || c.status === 'error');
      const warn = list.some((c) => c.status === 'warn');
      const dot = document.createElementNS(ns, 'circle');
      dot.setAttribute('cx', x);
      dot.setAttribute('cy', y);
      dot.setAttribute('r', 7);
      dot.setAttribute('fill', bad ? p['st-critical'] : warn ? p['st-warning'] : p['st-good']);
      dot.setAttribute('stroke', p['chart-surface']);
      dot.setAttribute('stroke-width', 2);
      dot.dataset.code = code;
      dot.dataset.name = f.properties.name;
      dots.push(dot);
    });
    map.marks.replaceChildren(...dots);
  }

  function bindTips(svg) {
    const tip = $('[data-map-tip]');
    const wrap = svg.parentElement;
    svg.addEventListener('mousemove', (ev) => {
      const el = ev.target.closest('[data-name]');
      if (!el) { tip.hidden = true; return; }
      const code = el.dataset.code;
      const c = map.geo && map.geo.has_geo ? (map.geo.countries || []).find((x) => x.code === code) : null;
      const lines = [el.dataset.name + (code ? ' (' + code + ')' : '')];
      lines.push(!map.geo || !map.geo.has_geo ? 'No geo data for this video' : !c ? 'Not in the country list' : c.available ? 'Available' : 'Blocked');
      (checkedByCountry().get(code) || []).forEach((k) => {
        lines.push('Checked from ' + k.region + (k.city ? ' (' + k.city + ')' : '') + ': ' + k.check_type + ' ' + ({ ok: 'OK', warn: 'warning', fail: 'failing', error: 'check error' }[k.status] || k.status) + (k.summary ? ' · ' + k.summary : ''));
      });
      tip.replaceChildren(...lines.map((t, i) => { const d = document.createElement('div'); d.textContent = t; if (i === 0) d.className = 'tip-title'; return d; }));
      const box = wrap.getBoundingClientRect();
      tip.hidden = false;
      const x = Math.min(ev.clientX - box.left + 14, box.width - tip.offsetWidth - 4);
      tip.style.left = Math.max(4, x) + 'px';
      tip.style.top = (ev.clientY - box.top + 14) + 'px';
    });
    svg.addEventListener('mouseleave', () => { tip.hidden = true; });
  }

  function mapSummary() {
    const box = $('[data-map-summary]');
    const g = map.geo;
    if (!g) { box.textContent = ''; return; }
    const name = g.target.name;
    if (!g.has_geo) {
      box.textContent = name + ': no YouTube API result with geo data yet. Check it from Targets or Run.';
      return;
    }
    const blocked = g.countries.filter((c) => !c.available).map((c) => c.code);
    const total = g.countries.length;
    box.textContent = name + ': available in ' + g.available + ' of ' + total + ' countries' +
      (blocked.length === 0 ? ' (no region restrictions).' : blocked.length <= 20 ? '; blocked in ' + blocked.join(', ') + '.' : '; blocked in ' + blocked.length + ' countries.') +
      (g.checked.length ? ' Checked from: ' + [...new Set(g.checked.map((c) => c.country))].join(', ') + '.' : '');
  }

  async function showOnMap(id) {
    if (!id) return;
    try {
      await loadAtlas();
      map.geo = await getJSON('/api/geo/' + encodeURIComponent(id));
      colourMap();
      mapSummary();
    } catch (err) {
      console.error('map', err);
      $('[data-map-summary]').textContent = 'Could not load the map: ' + err.message;
    }
  }

  const VIDEO_KINDS = new Set(['video', 'short', 'live']);
  const isMapTarget = (row) => row && row.platform === 'youtube' && VIDEO_KINDS.has(row.kind);

  async function loadMapTargets() {
    const sel = $('[data-map-target]');
    if (!sel) return;
    try {
      const data = await getJSON('/api/status');
      const rows = (data.rows || []).filter(isMapTarget);
      if (!rows.length) {
        sel.replaceChildren(new Option('No YouTube videos yet', ''));
        sel.disabled = true;
        $('[data-map-summary]').textContent = 'Add a YouTube video on Targets to see where it is available.';
        await loadAtlas();
        colourMap();
        return;
      }
      sel.replaceChildren(...rows.map((r) => new Option(r.display_name || r.external_id, r.id)));
      const wanted = new URLSearchParams(location.search).get('map');
      const pick = rows.find((r) => String(r.id) === wanted) || rows.find((r) => r.status === 'fail' || r.status === 'warn') || rows[0];
      sel.value = String(pick.id);
      showOnMap(pick.id);
    } catch (err) {
      console.error('map targets', err);
    }
  }

  // ---------- drawer ----------
  let lastFocus = null;
  async function openDrawer(row) {
    const drawer = $('#drawer');
    const body = $('[data-drawer-body]', drawer);
    lastFocus = document.activeElement;
    body.innerHTML = '<p class="muted">Loading…</p>';
    drawer.hidden = false;
    $('.drawer-backdrop').hidden = false;
    document.body.classList.add('drawer-open');
    $('.drawer-close', drawer).focus();
    try {
      const res = await fetch('/targets/' + encodeURIComponent(row.id) + '/drawer', { credentials: 'same-origin' });
      if (res.status === 401) { window.location.href = '/login'; return; }
      if (!res.ok) throw new Error('HTTP ' + res.status);
      body.innerHTML = await res.text(); // server-rendered, escaped by html/template
    } catch (err) {
      body.textContent = 'Could not load this target: ' + err.message;
    }
    // Rows that are YouTube videos also move the world map to them.
    const sel = $('[data-map-target]');
    if (isMapTarget(row) && sel && [...sel.options].some((o) => o.value === String(row.id))) {
      sel.value = String(row.id);
      showOnMap(row.id);
    }
  }

  function closeDrawer() {
    const drawer = $('#drawer');
    if (!drawer || drawer.hidden) return;
    drawer.hidden = true;
    $('.drawer-backdrop').hidden = true;
    document.body.classList.remove('drawer-open');
    if (lastFocus && lastFocus.focus) lastFocus.focus();
  }

  // ---------- wiring ----------
  function init() {
    if (!$('#charts')) return;
    loadCharts();
    loadMapTargets();

    $('[data-charts-hours]').addEventListener('change', loadCharts);
    $('[data-map-target]').addEventListener('change', (e) => showOnMap(e.target.value));

    document.querySelectorAll('[data-group-tag]').forEach((box) => {
      box.addEventListener('change', () => {
        const el = document.getElementById(box.dataset.groupTag);
        if (!el || !el._grid || !window.GeoGrid) return;
        el.dataset.groupTag = box.checked ? '1' : '';
        window.GeoGrid.apply(el);
      });
    });

    document.addEventListener('grid-row-click', (e) => { if (e.detail && e.detail.id) openDrawer(e.detail); });
    document.querySelectorAll('[data-drawer-close]').forEach((b) => b.addEventListener('click', closeDrawer));
    document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeDrawer(); });

    // Re-draw in the other theme's colours when the OS switches light/dark.
    window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => { drawCharts(); colourMap(); });
  }

  // Deferred scripts run in order, so Chart.js and d3 are loaded by now.
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
