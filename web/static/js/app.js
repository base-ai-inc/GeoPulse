// GeoPulse front-end helpers: AG Grid setup for any element with data-grid,
// CSV export, grid query parameters and grid actions (check / delete).
(function () {
  'use strict';

  const csrf = () => (document.querySelector('meta[name="csrf-token"]') || {}).content || '';
  const fmtTime = (p) => (p.value ? new Date(p.value * 1000).toLocaleString() : '—');
  const STATUS_LABEL = { ok: 'OK', warn: 'Warning', fail: 'Failing', error: 'Check error', '': 'Not checked' };

  function statusCell(p) {
    const s = p.value || '';
    const el = document.createElement('span');
    el.className = 'status status-' + (s || 'none');
    el.textContent = STATUS_LABEL[s] || s;
    return el;
  }

  function nameCell(p) {
    if (!p.data) return p.value;
    const a = document.createElement('a');
    a.href = '/targets/' + encodeURIComponent(p.data.id);
    a.textContent = p.value || p.data.external_id;
    return a;
  }

  const statusOrder = { fail: 0, error: 1, warn: 2, ok: 3, '': 4 };
  const statusCol = {
    field: 'status', headerName: 'Status', maxWidth: 140, cellRenderer: statusCell,
    comparator: (a, b) => (statusOrder[a || ''] ?? 9) - (statusOrder[b || ''] ?? 9),
  };

  // Latest status: one column per region (worst of that region's newest results),
  // and optional grouping by tag (a row per tag, tag column first and sorted).
  function statusData(el, data) {
    const regionCols = (data.regions || []).map((r) => ({
      colId: 'region:' + r, headerName: r, minWidth: 110, maxWidth: 150, flex: 0,
      valueGetter: (p) => (p.data && p.data.regions && p.data.regions[r]) || '',
      cellRenderer: statusCell,
      comparator: statusCol.comparator,
    }));
    const base = grids.status.columnDefs;
    let rows = data.rows || [];
    let cols = [base[0], base[1], ...regionCols, ...base.slice(2)];
    if (el.dataset.groupTag === '1') {
      rows = rows.flatMap((row) => {
        const tags = (row.tags || '').split(',').map((t) => t.trim()).filter(Boolean);
        return (tags.length ? tags : ['(no tag)']).map((t) => Object.assign({}, row, { _tag: t }));
      });
      cols = [{ field: '_tag', headerName: 'Tag', sort: 'asc', minWidth: 140, maxWidth: 220, flex: 0 }, ...cols];
    }
    return { columnDefs: cols, rows };
  }

  const grids = {
    status: {
      url: '/api/status',
      prepare: statusData,
      columnDefs: [
        statusCol,
        { field: 'display_name', headerName: 'Target', minWidth: 220, cellRenderer: nameCell },
        { field: 'platform', maxWidth: 130 },
        { field: 'kind', maxWidth: 120 },
        { field: 'summary', headerName: 'Issues', minWidth: 260, tooltipField: 'summary' },
        { field: 'tags' },
        { field: 'last_checked', headerName: 'Last checked', valueFormatter: fmtTime, maxWidth: 200 },
      ],
    },
    regions: {
      url: '/api/regions',
      columnDefs: [
        { field: 'region' },
        { field: 'public_ip', headerName: 'Public IP' },
        { field: 'checks', headerName: 'Checks', type: 'numericColumn' },
        { field: 'last_at', headerName: 'Last check', valueFormatter: fmtTime },
      ],
    },
    targets: {
      url: '/api/targets',
      columnDefs: [
        statusCol,
        { field: 'display_name', headerName: 'Name', minWidth: 220, cellRenderer: nameCell },
        { field: 'platform', maxWidth: 130 },
        { field: 'kind', maxWidth: 120 },
        { field: 'summary', headerName: 'Issues', minWidth: 240, tooltipField: 'summary' },
        { field: 'tags' },
        { field: 'enabled', maxWidth: 110 },
        { field: 'last_checked', headerName: 'Last checked', valueFormatter: fmtTime, maxWidth: 200 },
        { field: 'external_id', headerName: 'ID', hide: true },
        { field: 'url', headerName: 'URL', hide: true },
      ],
    },
  };

  const params = {}; // grid element id -> query params

  async function load(el) {
    const cfg = grids[el.dataset.grid];
    const qs = new URLSearchParams(params[el.id] || {}).toString();
    try {
      const res = await fetch(cfg.url + (qs ? '?' + qs : ''), {
        headers: { Accept: 'application/json' },
        credentials: 'same-origin',
      });
      if (res.status === 401) { window.location.href = '/login'; return; }
      if (!res.ok) throw new Error('HTTP ' + res.status);
      const data = await res.json();
      el._data = data;
      apply(el);
    } catch (err) {
      console.error('grid load failed', el.dataset.grid, err);
      el._grid.setGridOption('rowData', []);
    }
  }

  // apply (re)builds a grid's columns and rows from the last loaded data.
  function apply(el) {
    const cfg = grids[el.dataset.grid];
    const data = el._data || { rows: [] };
    if (cfg.prepare) {
      const out = cfg.prepare(el, data);
      el._grid.setGridOption('columnDefs', out.columnDefs);
      el._grid.setGridOption('rowData', out.rows);
    } else {
      el._grid.setGridOption('rowData', data.rows || []);
    }
  }
  window.GeoGrid = { apply, load };

  function setup(el) {
    const cfg = grids[el.dataset.grid];
    if (!cfg || !window.agGrid) return;
    const empty = document.createElement('span');
    empty.textContent = el.dataset.empty || 'No rows yet';
    const opts = {
      columnDefs: cfg.columnDefs,
      rowData: null,
      domLayout: 'autoHeight',
      defaultColDef: { sortable: true, filter: true, resizable: true, flex: 1, minWidth: 110 },
      overlayNoRowsTemplate: empty.outerHTML,
      pagination: true,
      paginationPageSize: 50,
      paginationPageSizeSelector: [25, 50, 100, 500],
      getRowId: (p) => String(p.data.id ?? (p.data.region + '|' + p.data.public_ip)) + (p.data._tag != null ? '|' + p.data._tag : ''),
    };
    if (el.dataset.selectable) {
      opts.rowSelection = { mode: 'multiRow', checkboxes: true, headerCheckbox: true, enableClickSelection: false };
    }
    if (el.dataset.rowClick) {
      opts.rowClass = 'row-clickable';
      opts.onRowClicked = (e) => {
        // Links inside the row (the target name) keep their own behaviour.
        if (e.event && e.event.target.closest('a, button, input')) return;
        el.dispatchEvent(new CustomEvent('grid-row-click', { detail: e.data, bubbles: true }));
      };
    }
    el._grid = window.agGrid.createGrid(el, opts);
    load(el);
  }

  function message(text, kind) {
    const box = document.getElementById('grid-msg');
    if (!box) { if (text) alert(text); return; }
    box.className = 'grid-msg' + (kind ? ' ' + kind : '');
    box.textContent = text || '';
  }

  async function postJSON(url, body) {
    const res = await fetch(url, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf(), Accept: 'application/json' },
      body: JSON.stringify(body),
    });
    let data = {};
    try { data = await res.json(); } catch (_) { /* non-JSON error */ }
    if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
    return data;
  }

  async function gridAction(btn) {
    const el = document.getElementById(btn.dataset.gridTarget);
    if (!el || !el._grid) return;
    const action = btn.dataset.gridAction;
    const ids = el._grid.getSelectedRows().map((r) => r.id);
    if (action !== 'check-all' && ids.length === 0) { message('Select one or more rows first.', 'warn'); return; }
    if (action === 'delete' && !confirm('Delete ' + ids.length + ' target(s) and their history?')) return;
    btn.disabled = true;
    message(action === 'delete' ? 'Deleting…' : 'Queuing…');
    try {
      if (action === 'delete') {
        const r = await postJSON('/api/targets/delete', { ids });
        message('Deleted ' + r.deleted + ' target(s).', 'ok');
      } else {
        const r = await postJSON('/api/targets/check', action === 'check-all' ? { all: true } : { ids });
        window.location.href = '/run?job=' + encodeURIComponent(r.job_id); // follow it live
        return;
      }
      load(el);
    } catch (err) {
      message(err.message, 'err');
    } finally {
      btn.disabled = false;
    }
  }

  function init() {
    document.querySelectorAll('[data-grid]').forEach(setup);

    document.querySelectorAll('[data-export-grid]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const el = document.getElementById(btn.dataset.exportGrid);
        if (el && el._grid) el._grid.exportDataAsCsv({ fileName: 'geopulse-' + el.dataset.grid + '.csv' });
      });
    });

    document.querySelectorAll('[data-grid-param]').forEach((input) => {
      input.addEventListener('change', () => {
        const el = document.getElementById(input.dataset.gridParam);
        if (!el || !el._grid) return;
        params[el.id] = Object.assign({}, params[el.id], { [input.dataset.param]: input.value });
        load(el);
      });
    });

    document.querySelectorAll('[data-grid-action]').forEach((btn) => {
      btn.addEventListener('click', () => gridAction(btn));
    });

    // HTMX responses that change targets send HX-Trigger: targets-changed.
    document.body.addEventListener('targets-changed', () => {
      document.querySelectorAll('[data-grid="targets"],[data-grid="status"]').forEach((el) => el._grid && load(el));
    });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();

// Admin → Wall form: grid size and one row per panel.
document.addEventListener("alpine:init", () => {
  const labels = {
    youtube: "YouTube video", youtube_live: "YouTube channel live", youtube_playlist: "YouTube playlist",
    twitch: "Twitch", vimeo: "Vimeo", web: "Web page",
  };
  window.Alpine.data("wallForm", function () {
    const saved = JSON.parse(this.$el.dataset.wall || "{}");
    return {
      cols: saved.cols || 2,
      rows: saved.rows || 2,
      maxCols: Number(this.$el.dataset.maxCols) || 6,
      maxRows: Number(this.$el.dataset.maxRows) || 6,
      panels: (saved.panels || []).map((p) => ({ title: p.title || "", url: p.url || "", kind: p.kind || "", saved: p.url || "", loop: !!p.loop })),
      get shown() {
        while (this.panels.length < this.cols * this.rows) this.panels.push({ title: "", url: "", kind: "", saved: "", loop: false });
        return this.panels.slice(0, this.cols * this.rows);
      },
      // Known not to loop: live, Twitch, web. A changed link is checked on save.
      loopable(p) {
        if (!p.url.trim()) return false;
        if (p.url !== p.saved) return true;
        return ["youtube", "youtube_playlist", "vimeo"].includes(p.kind);
      },
      get allLoop() {
        const l = this.shown.filter((p) => this.loopable(p));
        return l.length > 0 && l.every((p) => p.loop);
      },
      setAllLoop(on) {
        this.shown.forEach((p) => { if (this.loopable(p)) p.loop = on; });
      },
      label(p) {
        if (!p.url.trim()) return "empty";
        return p.url === p.saved && labels[p.kind] ? labels[p.kind] : "checked on save";
      },
      move(i, d) {
        const j = i + d;
        [this.panels[i], this.panels[j]] = [this.panels[j], this.panels[i]];
      },
      clear(i) {
        this.panels[i] = { title: "", url: "", kind: "", saved: "", loop: false };
      },
    };
  });
});

// Schedule "When" picker: a preset or a custom cron expression, with the next
// run times (or why it isn't allowed) checked on the server.
document.addEventListener("alpine:init", () => {
  window.Alpine.data("cronField", function () {
    const start = (this.$el.dataset.cron || "").trim();
    const presets = Array.from(this.$el.querySelectorAll('select[name="cron_preset"] option')).map((o) => o.value);
    const isPreset = presets.includes(start) && start !== "custom";
    return {
      preset: isPreset ? start : "custom",
      custom: isPreset ? "" : start,
      next: [],
      error: "",
      init() { this.$nextTick(() => this.check()); },
      value() { return this.preset === "custom" ? this.custom : this.preset; },
      async check() {
        const v = this.value().trim();
        this.next = []; this.error = "";
        if (!v) return;
        try {
          const res = await fetch("/api/schedules/preview?cron=" + encodeURIComponent(v), { credentials: "same-origin", headers: { Accept: "application/json" } });
          const d = await res.json();
          if (v !== this.value().trim()) return; // changed while waiting
          if (d.ok) this.next = d.next || []; else this.error = d.error || "Not a valid schedule.";
        } catch (_) { /* offline: the server checks again on save */ }
      },
    };
  });
});

// Sortable tables: <table data-sortable> with <th data-sort="num|text">.
// Click a heading (or press Enter on it) to sort; click again to reverse.
// Number columns read data-value from the cell (e.g. a Unix time).
(function () {
  'use strict';
  function key(td, kind) {
    if (!td) return kind === 'num' ? 0 : '';
    const raw = td.dataset.value ?? td.textContent.trim();
    return kind === 'num' ? Number(raw) || 0 : raw.toLowerCase();
  }
  function sortBy(th) {
    const table = th.closest('table');
    const tbody = table.tBodies[0];
    if (!tbody) return;
    const col = th.cellIndex, kind = th.dataset.sort;
    // A new column starts newest/highest first for numbers, A–Z for text.
    const desc = th.getAttribute('aria-sort')
      ? th.getAttribute('aria-sort') === 'ascending'
      : kind === 'num';
    const rows = Array.from(tbody.rows).filter((r) => !r.querySelector('td[colspan]'));
    rows.sort((a, b) => {
      const x = key(a.cells[col], kind), y = key(b.cells[col], kind);
      const c = x < y ? -1 : x > y ? 1 : 0;
      return desc ? -c : c;
    });
    rows.forEach((r) => tbody.appendChild(r));
    table.querySelectorAll('th[aria-sort]').forEach((h) => h.removeAttribute('aria-sort'));
    th.setAttribute('aria-sort', desc ? 'descending' : 'ascending');
  }
  document.addEventListener('click', (e) => {
    const th = e.target.closest('table[data-sortable] th[data-sort]');
    if (th) sortBy(th);
  });
  document.addEventListener('keydown', (e) => {
    const th = e.target.closest && e.target.closest('table[data-sortable] th[data-sort]');
    if (th && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); sortBy(th); }
  });
  const init = () => document.querySelectorAll('table[data-sortable] th[data-sort]').forEach((th) => {
    th.tabIndex = 0;
    th.title = 'Sort by ' + th.textContent.trim();
  });
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init); else init();
})();
