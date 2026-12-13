// /run page: start a job, then follow it live over Server-Sent Events.
document.addEventListener('alpine:init', () => {
  const csrf = () => (document.querySelector('meta[name="csrf-token"]') || {}).content || '';
  const TASK_LABEL = { queued: 'Queued', running: 'Running…', done: 'Done', failed: 'Check error', skipped: 'Skipped', cancelled: 'Cancelled' };
  const RESULT_LABEL = { ok: 'OK', warn: 'Warning', fail: 'Failing' };

  function statusCell(p) {
    const d = p.data || {};
    const el = document.createElement('span');
    let cls = d.status, text = TASK_LABEL[d.status] || d.status;
    if (d.status === 'done') { cls = d.result_status; text = RESULT_LABEL[d.result_status] || d.result_status; }
    if (d.status === 'failed') cls = 'error';
    if (d.status === 'queued' || d.status === 'running' || d.status === 'cancelled') cls = 'none';
    el.className = 'status status-' + (cls || 'none');
    el.textContent = text;
    return el;
  }
  function targetCell(p) {
    if (!p.data) return p.value;
    const a = document.createElement('a');
    a.href = '/targets/' + encodeURIComponent(p.data.target_id);
    a.textContent = p.value || ('target ' + p.data.target_id);
    return a;
  }
  const order = { running: 0, queued: 1, failed: 2, done: 3, skipped: 4, cancelled: 5 };

  async function api(method, url, body) {
    const res = await fetch(url, {
      method, credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-CSRF-Token': csrf() },
      body: body ? JSON.stringify(body) : undefined,
    });
    let data = {};
    try { data = await res.json(); } catch (_) { /* empty */ }
    if (!res.ok) { const e = new Error(data.error || ('HTTP ' + res.status)); e.data = data; throw e; }
    return data;
  }

  window.Alpine.data('runPage', function () {
    let grid = null;
    let source = null;
    return {
      canRun: this.$el.dataset.canRun === '1',
      lines: '', all: false, tags: '', concurrency: 4, render: false, headed: false,
      busy: false, error: '', notes: [],
      schedOpen: false, schedName: '', schedMsg: '',
      job: null, jobs: [], live: false,

      init() {
        grid = window.agGrid.createGrid(document.getElementById('run-grid'), {
          columnDefs: [
            { field: 'status', headerName: 'Status', maxWidth: 140, cellRenderer: statusCell, sort: 'asc',
              comparator: (a, b) => (order[a] ?? 9) - (order[b] ?? 9) },
            { field: 'target', headerName: 'Target', minWidth: 220, cellRenderer: targetCell },
            { field: 'platform', maxWidth: 120 },
            { field: 'check_type', headerName: 'Check', maxWidth: 130 },
            { field: 'region', maxWidth: 110 },
            { headerName: 'Result / reason', minWidth: 300, valueGetter: (p) => p.data.error || p.data.summary, tooltipValueGetter: (p) => p.data.error || p.data.summary },
            { field: 'attempts', maxWidth: 110, type: 'numericColumn' },
          ],
          rowData: [],
          domLayout: 'autoHeight',
          defaultColDef: { sortable: true, filter: true, resizable: true, flex: 1, minWidth: 100 },
          pagination: true, paginationPageSize: 50, paginationPageSizeSelector: [50, 100, 500],
          getRowId: (p) => String(p.data.id),
        });
        this.loadJobs();
        const id = Number(this.$el.dataset.job) || 0;
        if (id) this.open(id);
        window.addEventListener('beforeunload', () => source && source.close());
      },

      c(k) { return this.job ? (this.job.counts[k] || 0) : 0; },
      finished() { return this.c('done') + this.c('failed') + this.c('skipped') + this.c('cancelled'); },
      pct() { const t = this.c('total'); return t ? Math.round(this.finished() * 100 / t) : 0; },
      jobClass(j) {
        j = j || this.job;
        if (!j) return 'none';
        if (j.status === 'done') return j.counts.failed ? 'error' : (j.counts.fail ? 'fail' : (j.counts.warn ? 'warn' : 'ok'));
        return j.status === 'cancelled' ? 'skipped' : 'none';
      },
      when(t) { return t ? new Date(t * 1000).toLocaleString() : '—'; },

      async loadJobs() {
        try { this.jobs = (await api('GET', '/api/jobs')).jobs || []; } catch (_) { /* ignore */ }
      },

      upsertJob(j) {
        this.job = j;
        const i = this.jobs.findIndex((x) => x.id === j.id);
        if (i >= 0) this.jobs[i] = j; else this.jobs.unshift(j);
      },

      open(id) {
        if (source) source.close();
        this.live = false;
        history.replaceState(null, '', '/run?job=' + id);
        source = new EventSource('/api/jobs/' + id + '/events');
        source.addEventListener('snapshot', (e) => {
          const d = JSON.parse(e.data);
          this.upsertJob(d.job);
          grid.setGridOption('rowData', d.tasks || []);
          this.live = true;
          this.closeIfDone();
        });
        source.addEventListener('progress', (e) => {
          const d = JSON.parse(e.data);
          this.upsertJob(d.job);
          if (d.tasks && d.tasks.length) {
            const update = [], add = [];
            d.tasks.forEach((t) => (grid.getRowNode(String(t.id)) ? update : add).push(t));
            grid.applyTransaction({ update, add });
          }
          this.closeIfDone();
        });
        source.onerror = () => { this.live = false; }; // EventSource reconnects by itself
      },

      closeIfDone() {
        if (this.job && this.job.finished_at && source) { source.close(); source = null; this.live = false; }
      },

      async submit(form) {
        this.error = ''; this.notes = []; this.busy = true;
        const checked = (name) => Array.from(form.querySelectorAll('input[name="' + name + '"]:checked')).map((i) => i.value);
        try {
          const r = await api('POST', '/api/jobs', {
            lines: this.lines, all: this.all, tags: this.tags, concurrency: this.concurrency,
            check_types: checked('check_types'), regions: checked('regions'), headed: this.render && this.headed,
          });
          this.notes = r.notes || [];
          this.open(r.job_id);
        } catch (e) {
          this.error = e.message;
          this.notes = (e.data && e.data.notes) || [];
        } finally {
          this.busy = false;
        }
      },

      // Save the current selection as a schedule (Admin → Schedules lists it).
      async saveSchedule(form) {
        this.error = ''; this.notes = []; this.schedMsg = ''; this.busy = true;
        const checked = (name) => Array.from(form.querySelectorAll('input[name="' + name + '"]:checked')).map((i) => i.value);
        const preset = form.querySelector('select[name="cron_preset"]').value;
        const cron = preset === 'custom' ? form.querySelector('input[name="cron"]').value : preset;
        try {
          const r = await api('POST', '/api/schedules', {
            name: this.schedName, cron, lines: this.lines, all: this.all, tags: this.tags, concurrency: this.concurrency,
            check_types: checked('check_types'), regions: checked('regions'),
          });
          this.notes = r.notes || [];
          this.schedMsg = 'Schedule saved' + (r.next_run ? '; first run ' + r.next_run : '') + '. Manage it in Admin → Schedules.';
          this.schedOpen = false;
        } catch (e) {
          this.error = e.message;
          this.notes = (e.data && e.data.notes) || [];
        } finally {
          this.busy = false;
        }
      },

      async cancel() {
        try { await api('POST', '/api/jobs/' + this.job.id + '/cancel', {}); } catch (e) { this.error = e.message; }
      },

      async retry() {
        try {
          const r = await api('POST', '/api/jobs/' + this.job.id + '/retry', {});
          if (r.retried) this.open(this.job.id); else this.error = 'Nothing to retry (failed tasks have used all 5 attempts).';
        } catch (e) { this.error = e.message; }
      },
    };
  });
});
