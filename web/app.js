/* ==========================================================================
   token bucket · rate limiting console
   Vanilla JS, no build step, no dependencies.
   ========================================================================== */
(() => {
'use strict';

/* --------------------------------------------------------------------------
   Utilities
   -------------------------------------------------------------------------- */
const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];

const esc = (v) => String(v).replace(/[&<>"']/g, (ch) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[ch]));

const fmtNum = (v, digits = 2) => {
  const n = Number(v);
  if (!Number.isFinite(n)) return '–';
  return n.toLocaleString('en-US', { maximumFractionDigits: digits });
};
const fmtInt = (v) => Number(v || 0).toLocaleString('en-US');

const fmtTime = (iso) => {
  if (!iso) return '–';
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? '–' : d.toLocaleTimeString('en-GB', { hour12: false });
};

let toastTimer;
function toast(message, kind = '') {
  const node = $('#toast');
  node.textContent = message;
  node.className = `toast${kind ? ` toast--${kind}` : ''} is-visible`;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => node.classList.remove('is-visible'), 3200);
}

/* --------------------------------------------------------------------------
   State
   -------------------------------------------------------------------------- */
const state = {
  algorithms: [],
  limiters: [],
  bucketsLimiter: '',
  simulation: null,
  lastLive: null,
};

const algorithmByName = (name) => state.algorithms.find((a) => a.name === name) || null;

/* --------------------------------------------------------------------------
   API client
   -------------------------------------------------------------------------- */
async function api(path, options = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    ...options,
  });
  const text = await res.text();
  let body = null;
  if (text) {
    try { body = JSON.parse(text); } catch { body = text; }
  }
  if (!res.ok) {
    const message = body && body.error && body.error.message
      ? body.error.message
      : `${res.status} ${res.statusText}`;
    throw new Error(message);
  }
  return body;
}

const endpoints = {
  health: () => api('/api/v1/health'),
  algorithms: () => api('/api/v1/algorithms'),
  limiters: () => api('/api/v1/limiters'),
  saveLimiter: (cfg) => api('/api/v1/limiters', { method: 'POST', body: JSON.stringify(cfg) }),
  deleteLimiter: (name) => api(`/api/v1/limiters/${encodeURIComponent(name)}`, { method: 'DELETE' }),
  check: (name, key, cost) => api(`/api/v1/limiters/${encodeURIComponent(name)}/check`, {
    method: 'POST', body: JSON.stringify({ key, cost }),
  }),
  peek: (name, key) => api(`/api/v1/limiters/${encodeURIComponent(name)}/peek?key=${encodeURIComponent(key)}`),
  reset: (name, key) => api(`/api/v1/limiters/${encodeURIComponent(name)}/reset`, {
    method: 'POST', body: JSON.stringify({ key }),
  }),
  buckets: (name) => api(`/api/v1/limiters/${encodeURIComponent(name)}/buckets`),
  stats: () => api('/api/v1/stats'),
  simulate: (params) => api(`/api/v1/simulate?${new URLSearchParams(params)}`),
};

function setStatus(kind, text) {
  const node = $('#status');
  node.className = `status${kind ? ` status--${kind}` : ''}`;
  $('#status-text').textContent = text;
}

/* --------------------------------------------------------------------------
   Navigation
   -------------------------------------------------------------------------- */
function showView(view) {
  $$('.tab').forEach((tab) => tab.classList.toggle('is-active', tab.dataset.view === view));
  $$('.view').forEach((section) => section.classList.toggle('is-active', section.id === `view-${view}`));
  if (view === 'limiters') { loadLimiters().catch(reportError); }
  if (view === 'buckets') { loadBucketsView().catch(reportError); }
}

function reportError(err) {
  console.error(err);
  toast(err.message || 'request failed', 'error');
}

/* --------------------------------------------------------------------------
   Algorithm selects and window fields
   -------------------------------------------------------------------------- */
function fillAlgorithmSelects() {
  const options = state.algorithms.map(
    (a) => `<option value="${esc(a.name)}">${esc(a.title)}</option>`,
  ).join('');
  $('#sim-algorithm').innerHTML = options;
  $('#limiter-algorithm').innerHTML = options;
  syncWindowFields();
}

function syncWindowFields() {
  const simAlgo = algorithmByName($('#sim-algorithm').value);
  $$('#sim-form .window-field').forEach((el) => { el.hidden = !(simAlgo && simAlgo.usesWindow); });
  const limAlgo = algorithmByName($('#limiter-algorithm').value);
  $$('#limiter-form .window-field').forEach((el) => { el.hidden = !(limAlgo && limAlgo.usesWindow); });
}

/* --------------------------------------------------------------------------
   Simulation chart
   -------------------------------------------------------------------------- */
function drawChart(steps, capacity) {
  const canvas = $('#sim-chart');
  const wrap = canvas.parentElement;
  const width = Math.max(320, wrap.clientWidth);
  const height = 280;
  const dpr = window.devicePixelRatio || 1;
  canvas.width = width * dpr;
  canvas.height = height * dpr;

  const ctx = canvas.getContext('2d');
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, width, height);

  const pad = { top: 14, right: 12, bottom: 26, left: 34 };
  const plotW = width - pad.left - pad.right;
  const plotH = height - pad.top - pad.bottom;
  const maxY = Math.max(capacity, 1);

  const x = (i) => pad.left + (steps.length <= 1 ? plotW / 2 : (i / (steps.length - 1)) * plotW);
  const y = (v) => pad.top + plotH - (Math.min(Math.max(v, 0), maxY) / maxY) * plotH;

  // Horizontal grid.
  ctx.strokeStyle = '#efeeeb';
  ctx.lineWidth = 1;
  ctx.fillStyle = '#a3a29d';
  ctx.font = '10px Inter, sans-serif';
  ctx.textAlign = 'right';
  ctx.textBaseline = 'middle';
  for (let g = 0; g <= 4; g++) {
    const value = (maxY / 4) * g;
    const gy = y(value);
    ctx.beginPath();
    ctx.moveTo(pad.left, gy);
    ctx.lineTo(width - pad.right, gy);
    ctx.stroke();
    ctx.fillText(fmtNum(value, 1), pad.left - 8, gy);
  }

  // Capacity line.
  ctx.save();
  ctx.setLineDash([4, 4]);
  ctx.strokeStyle = '#c9c8c2';
  ctx.beginPath();
  ctx.moveTo(pad.left, y(capacity));
  ctx.lineTo(width - pad.right, y(capacity));
  ctx.stroke();
  ctx.restore();

  if (!steps.length) return;

  // Area under the remaining-level line.
  const gradient = ctx.createLinearGradient(0, pad.top, 0, height - pad.bottom);
  gradient.addColorStop(0, 'rgba(25, 25, 24, 0.10)');
  gradient.addColorStop(1, 'rgba(25, 25, 24, 0.00)');
  ctx.beginPath();
  ctx.moveTo(x(0), y(steps[0].remaining));
  steps.forEach((step, i) => ctx.lineTo(x(i), y(step.remaining)));
  ctx.lineTo(x(steps.length - 1), y(0));
  ctx.lineTo(x(0), y(0));
  ctx.closePath();
  ctx.fillStyle = gradient;
  ctx.fill();

  // Level line.
  ctx.beginPath();
  steps.forEach((step, i) => (i === 0 ? ctx.moveTo(x(i), y(step.remaining)) : ctx.lineTo(x(i), y(step.remaining))));
  ctx.strokeStyle = '#191918';
  ctx.lineWidth = 1.8;
  ctx.lineJoin = 'round';
  ctx.stroke();

  // Decision markers at the baseline.
  const baseY = height - pad.bottom + 10;
  steps.forEach((step, i) => {
    ctx.beginPath();
    ctx.arc(x(i), baseY, 2.4, 0, Math.PI * 2);
    ctx.fillStyle = step.allowed ? '#1a7f4b' : '#b3261e';
    ctx.fill();
  });

  // X axis labels.
  ctx.fillStyle = '#a3a29d';
  ctx.textAlign = 'center';
  ctx.textBaseline = 'top';
  const labelEvery = Math.max(1, Math.ceil(steps.length / 6));
  steps.forEach((step, i) => {
    if (i % labelEvery !== 0 && i !== steps.length - 1) return;
    ctx.fillText(`${fmtNum(step.atMs / 1000, 1)}s`, x(i), height - pad.bottom + 16);
  });
}

function renderSimulation(sim) {
  state.simulation = sim;
  const { steps, summary, config } = sim;
  drawChart(steps, config.capacity);

  $('#sim-allowed').textContent = fmtInt(summary.allowed);
  $('#sim-denied').textContent = fmtInt(summary.denied);
  $('#sim-final').textContent = fmtNum(summary.finalRemaining);
  $('#sim-retry').textContent = summary.peakRetryMs >= 0
    ? `${fmtInt(summary.peakRetryMs)} ms`
    : 'never';
  $('#sim-caption').textContent =
    `${config.algorithm} · ${config.requests} requests every ${config.intervalMs} ms · cost ${config.cost}`;
}

async function runSimulation() {
  const params = {
    algorithm: $('#sim-algorithm').value,
    capacity: $('#sim-capacity').value,
    refillRate: $('#sim-refill').value,
    windowMs: $('#sim-window').value,
    cost: $('#sim-cost').value,
    requests: $('#sim-requests').value,
    intervalMs: $('#sim-interval').value,
  };
  const button = $('#sim-form button[type="submit"]');
  button.disabled = true;
  try {
    renderSimulation(await endpoints.simulate(params));
  } finally {
    button.disabled = false;
  }
}

/* --------------------------------------------------------------------------
   Live requests
   -------------------------------------------------------------------------- */
async function sendBurst() {
  const name = $('#live-limiter').value;
  const key = $('#live-key').value;
  const cost = Number($('#live-cost').value) || 1;
  const times = Math.min(50, Math.max(1, Number($('#live-times').value) || 1));
  if (!name) { toast('no limiter available', 'error'); return; }

  const results = [];
  for (let i = 0; i < times; i++) {
    try {
      results.push(await endpoints.check(name, key, cost));
    } catch (err) {
      reportError(err);
      break;
    }
  }
  renderLiveResults(results);
  await renderLiveState(name, key);
}

function renderLiveResults(results) {
  const box = $('#live-results');
  if (!results.length) { box.innerHTML = '<p class="empty">No decisions.</p>'; return; }
  box.innerHTML = results.map((res, i) => `
    <span class="result-chip ${res.allowed ? 'result-chip--ok' : 'result-chip--bad'}"
          title="request ${i + 1} · remaining ${fmtNum(res.remaining)} · retry ${res.retryAfterMs} ms">
      ${res.allowed ? '✓' : '✗'} #${i + 1} · ${fmtNum(res.remaining)}
    </span>`).join('');
}

async function renderLiveState(name, key) {
  $('#live-state-key').textContent = `${name} · ${key}`;
  const box = $('#live-state');

  let peek = null;
  let buckets = [];
  try {
    [peek, buckets] = await Promise.all([endpoints.peek(name, key), endpoints.buckets(name)]);
  } catch (err) {
    reportError(err);
    return;
  }
  const bucket = buckets.find((b) => b.key === key);
  const limiter = state.limiters.find((l) => l.name === name);
  const capacity = limiter ? limiter.capacity : Math.max(peek.limit, 1);
  const remaining = Math.max(0, peek.remaining);
  const ratio = Math.min(1, remaining / Math.max(capacity, 1));

  const gaugeClass = peek.allowed ? (ratio > 0.25 ? 'gauge-fill--ok' : '') : 'gauge-fill--bad';
  const rows = [
    ['Allowed now', peek.allowed ? 'yes' : 'no'],
    ['Remaining', fmtNum(remaining)],
    ['Limit', fmtNum(peek.limit)],
    ['Retry after', peek.retryAfterMs < 0 ? 'never' : `${fmtInt(peek.retryAfterMs)} ms`],
    ['Reset after', peek.resetAfterMs < 0 ? 'never' : `${fmtInt(peek.resetAfterMs)} ms`],
  ];
  if (bucket) {
    rows.push(
      ['Bucket level', fmtNum(bucket.level)],
      ['Window count', fmtNum(bucket.count)],
      ['Previous window', fmtNum(bucket.prevCount)],
      ['Updated', fmtTime(bucket.updatedAt)],
      ['Expires', fmtTime(bucket.expiresAt)],
    );
  }

  box.innerHTML = `
    <div class="gauge">
      <div class="gauge-head">
        <span>Remaining capacity</span>
        <strong>${fmtNum(remaining)} / ${fmtNum(capacity)}</strong>
      </div>
      <div class="gauge-track"><div class="gauge-fill ${gaugeClass}" style="width:${(ratio * 100).toFixed(1)}%"></div></div>
    </div>
    <dl class="kv">${rows.map(([k, v]) => `<dt>${k}</dt><dd>${esc(v)}</dd>`).join('')}</dl>`;
}

/* --------------------------------------------------------------------------
   Limiters
   -------------------------------------------------------------------------- */
async function loadLimiters() {
  state.limiters = await endpoints.limiters();
  renderLimiterList();
  renderLimiterSelects();
}

function renderLimiterList() {
  const box = $('#limiters-list');
  if (!state.limiters.length) {
    box.innerHTML = '<p class="empty">No limiters yet. Create one on the right.</p>';
    return;
  }
  box.innerHTML = state.limiters.map((l) => {
    const algo = algorithmByName(l.algorithm);
    const windowPart = algo && algo.usesWindow ? ` · window ${fmtInt(l.windowMs)} ms` : '';
    return `
    <article class="limiter">
      <div>
        <div class="limiter-head">
          <span class="limiter-name">${esc(l.name)}</span>
          <span class="badge">${esc(l.algorithm)}</span>
        </div>
        <div class="limiter-config">
          capacity ${fmtNum(l.capacity)} · refill ${fmtNum(l.refillRate)}/s${windowPart}
          · ttl ${fmtInt(Math.round(l.ttlMs / 1000))}s
        </div>
        <div class="limiter-counters">
          <span>buckets <b>${fmtInt(l.buckets)}</b></span>
          <span>requests <b>${fmtInt(l.requests)}</b></span>
          <span>allowed <b>${fmtInt(l.allowed)}</b></span>
          <span>denied <b>${fmtInt(l.denied)}</b></span>
        </div>
      </div>
      <div class="limiter-actions">
        <button class="btn btn--danger btn--sm" data-delete="${esc(l.name)}" type="button">Delete</button>
      </div>
    </article>`;
  }).join('');
}

function renderLimiterSelects() {
  const options = state.limiters.map(
    (l) => `<option value="${esc(l.name)}">${esc(l.name)}</option>`,
  ).join('');
  const live = $('#live-limiter');
  const current = live.value;
  live.innerHTML = options;
  if (state.limiters.some((l) => l.name === current)) live.value = current;

  const buckets = $('#buckets-limiter');
  const bucketCurrent = state.bucketsLimiter || buckets.value;
  buckets.innerHTML = options;
  if (state.limiters.some((l) => l.name === bucketCurrent)) {
    buckets.value = bucketCurrent;
    state.bucketsLimiter = bucketCurrent;
  } else {
    state.bucketsLimiter = state.limiters[0]?.name || '';
  }
}

async function saveLimiter() {
  const cfg = {
    name: $('#limiter-name').value.trim(),
    algorithm: $('#limiter-algorithm').value,
    capacity: Number($('#limiter-capacity').value),
    refillRate: Number($('#limiter-refill').value),
    windowMs: Number($('#limiter-window').value),
    ttlMs: Math.round(Number($('#limiter-ttl').value) * 1000),
  };
  try {
    const info = await endpoints.saveLimiter(cfg);
    toast(`limiter ${info.name} saved`, 'ok');
    await loadLimiters();
    await loadBucketsView();
  } catch (err) {
    reportError(err);
  }
}

async function deleteLimiter(name) {
  if (!window.confirm(`Delete limiter “${name}” and all of its buckets?`)) return;
  try {
    await endpoints.deleteLimiter(name);
    toast(`limiter ${name} deleted`, 'ok');
    await loadLimiters();
    await loadBucketsView();
  } catch (err) {
    reportError(err);
  }
}

/* --------------------------------------------------------------------------
   Buckets
   -------------------------------------------------------------------------- */
async function loadBucketsView() {
  const stats = await endpoints.stats();
  $('#stats-limiters').textContent = fmtInt(stats.limiters);
  $('#stats-buckets').textContent = fmtInt(stats.buckets);
  $('#stats-requests').textContent = fmtInt(stats.requests);
  $('#stats-decisions').textContent = `${fmtInt(stats.allowed)} / ${fmtInt(stats.denied)}`;

  if (!state.limiters.length) await loadLimiters();
  const name = $('#buckets-limiter').value || state.bucketsLimiter || state.limiters[0]?.name;
  state.bucketsLimiter = name;
  await loadBuckets(name);
}

async function loadBuckets(name) {
  const tbody = $('#buckets-tbody');
  if (!name) {
    tbody.innerHTML = '<tr><td colspan="6" class="empty">No limiter selected.</td></tr>';
    return;
  }
  const limiter = state.limiters.find((l) => l.name === name);
  const capacity = limiter ? Math.max(limiter.capacity, 1) : 1;
  let buckets;
  try {
    buckets = await endpoints.buckets(name);
  } catch (err) {
    tbody.innerHTML = `<tr><td colspan="6" class="empty">${esc(err.message)}</td></tr>`;
    return;
  }
  if (!buckets.length) {
    tbody.innerHTML = '<tr><td colspan="6" class="empty">No buckets yet. Send requests from the Playground.</td></tr>';
    return;
  }
  tbody.innerHTML = buckets.map((bucket) => {
    const level = Math.max(0, bucket.level);
    const ratio = Math.min(1, level / capacity);
    return `
      <tr>
        <td class="strong">${esc(bucket.key)}</td>
        <td>
          <span class="level-cell">
            <span class="level-track"><span class="level-fill" style="width:${(ratio * 100).toFixed(1)}%"></span></span>
            <span class="level-num">${fmtNum(level)}</span>
          </span>
        </td>
        <td class="right mono">${fmtNum(bucket.count)} / ${fmtNum(bucket.prevCount)}</td>
        <td>${fmtTime(bucket.updatedAt)}</td>
        <td>${fmtTime(bucket.expiresAt)}</td>
        <td class="right">
          <button class="btn btn--ghost btn--sm" data-reset="${esc(bucket.key)}" type="button">Reset</button>
        </td>
      </tr>`;
  }).join('');
}

async function resetBucket(key) {
  const name = $('#buckets-limiter').value;
  try {
    await endpoints.reset(name, key);
    toast(`bucket ${key} reset`, 'ok');
    await loadBuckets(name);
  } catch (err) {
    reportError(err);
  }
}

/* --------------------------------------------------------------------------
   Wiring
   -------------------------------------------------------------------------- */
function wire() {
  $$('.tab').forEach((tab) => tab.addEventListener('click', () => showView(tab.dataset.view)));

  $('#sim-form').addEventListener('submit', (ev) => {
    ev.preventDefault();
    runSimulation().catch(reportError);
  });
  $('#sim-algorithm').addEventListener('change', syncWindowFields);

  $('#live-form').addEventListener('submit', (ev) => {
    ev.preventDefault();
    sendBurst().catch(reportError);
  });

  $('#limiter-form').addEventListener('submit', (ev) => {
    ev.preventDefault();
    saveLimiter();
  });
  $('#limiter-algorithm').addEventListener('change', syncWindowFields);
  $('#limiters-refresh').addEventListener('click', () => loadLimiters().catch(reportError));
  $('#limiters-list').addEventListener('click', (ev) => {
    const btn = ev.target.closest('[data-delete]');
    if (btn) deleteLimiter(btn.dataset.delete);
  });

  $('#buckets-refresh').addEventListener('click', () => loadBucketsView().catch(reportError));
  $('#buckets-limiter').addEventListener('change', (ev) => {
    state.bucketsLimiter = ev.target.value;
    loadBuckets(ev.target.value).catch(reportError);
  });
  $('#buckets-tbody').addEventListener('click', (ev) => {
    const btn = ev.target.closest('[data-reset]');
    if (btn) resetBucket(btn.dataset.reset);
  });

  window.addEventListener('resize', () => {
    if (state.simulation) {
      drawChart(state.simulation.steps, state.simulation.config.capacity);
    }
  });
}

/* --------------------------------------------------------------------------
   Boot
   -------------------------------------------------------------------------- */
async function boot() {
  wire();
  try {
    const health = await endpoints.health();
    setStatus('live', `live · ${health.version}`);
    state.algorithms = await endpoints.algorithms();
    fillAlgorithmSelects();
    await loadLimiters();
    await runSimulation();
  } catch (err) {
    setStatus('error', 'offline');
    reportError(err);
    return;
  }
}

document.addEventListener('DOMContentLoaded', boot);
})();
