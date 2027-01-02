const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const crypto = require('node:crypto');
const vm = require('node:vm');

const HTMX_PATH = 'internal/server/web/htmx.min.js';
const APP_PATH = 'internal/server/web/app.js';
const PIN = 'd6fdc75f204e6bdefa99b69bf1e6d4ac69b8a364f77929f45c13476b4000f717';

function sha256(p) {
  return crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex');
}

function makeEnv() {
  const listeners = {};
  const htmx = {
    on: (ev, cb) => { listeners[ev] = cb; }
  };
  const elements = {
    'investigation': { querySelector: (sel) => sel === 'form' ? makeForm() : null },
    'results-region': { innerHTML: '', hidden: false, setAttribute: () => {}, removeAttribute: () => {} },
    'status': { textContent: '', appendChild: () => {} },
    'detail-region': { innerHTML: '' },
    'detail-heading': { focus: () => {} },
    'results-heading': { focus: () => {} }
  };
  const form = makeForm();
  function makeForm() {
    return {
      tagName: 'FORM',
      querySelector: (sel) => {
        if (sel === 'input[name="csrf"]') return { value: '' };
        if (sel === 'input[name="source"]') return { value: '' };
        if (sel === 'input[name="from"]') return { value: '' };
        if (sel === 'input[name="to"]') return { value: '' };
        if (sel === 'input[name="severity"]') return { value: '' };
        if (sel === 'input[name="term"]') return { value: '' };
        if (sel === 'button[type=submit]') return { disabled: false, setAttribute: () => {}, removeAttribute: () => {} };
        return null;
      }
    };
  }
  const cursors = [];
  const doc = {
    getElementById: (id) => elements[id] || null,
    querySelector: (sel) => {
      if (sel === 'input[name="generation"]') return { value: '1' };
      if (sel === 'input[name="sequence"]') return { value: '1' };
      return null;
    },
    querySelectorAll: (sel) => sel === 'input[name="cursor"]' ? cursors : [],
    createElement: () => ({ href: '', textContent: '' }),
    addEventListener: () => {}
  };
  const win = {
    addEventListener: () => {},
    location: {
      origin: 'http://localhost:8080',
      href: 'http://localhost:8080/investigate',
      replaced: [],
      reload: () => {},
      replace(url) { this.replaced.push(url); this.href = url; }
    }
  };
  const sandbox = {
    document: doc,
    window: win,
    htmx: htmx,
    WeakMap: WeakMap,
    URL: URL,
    location: win.location,
    console: { log: () => {} }
  };
  sandbox.window.location = win.location;
  return { sandbox, listeners, elements, form, cursors };
}

function focusFixture() {
  const env = makeEnv();
  const fields = {
    csrf: { value: 'tok' }, source: { value: 'src_demo_api' },
    from: { value: '2026-01-02T03:00:00Z' }, to: { value: '2026-01-02T03:15:00Z' },
    severity: { value: '9' }, trace_id: { value: '4bf92f3577b34da6a3ce929d0e0e4736' }, term: { value: 'synthetic' }
  };
  const form = {
    tagName: 'FORM',
    querySelector: (sel) => {
      if (sel === 'input[name="csrf"]') return fields.csrf;
      if (sel === 'input[name="source"]') return fields.source;
      if (sel === 'input[name="from"]') return fields.from;
      if (sel === 'input[name="to"]') return fields.to;
      if (sel === 'input[name="severity"]') return fields.severity;
      if (sel === 'input[name="trace_id"]') return fields.trace_id;
      if (sel === 'input[name="term"]') return fields.term;
      if (sel === 'button[type=submit]') return { disabled: false, setAttribute: () => {}, removeAttribute: () => {} };
      return null;
    }
  };
  env.elements['investigation'] = { querySelector: (sel) => sel === 'form' ? form : null };
  env.elements['results-region'].innerHTML = '<div id="protected-results">data</div>';
  env.elements['detail-region'].innerHTML = '<div id="protected-detail">data</div>';
  env.elements['status'].focusCount = 0;
  env.elements['status'].link = null;
  env.elements['status'].focus = () => { env.elements['status'].focusCount++; };
  env.elements['status'].appendChild = (el) => { env.elements['status'].link = el; };
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);
  const fixture = { sandbox: env.sandbox, listeners: env.listeners, elements: env.elements, fields, focusCount: () => env.elements['status'].focusCount, link: () => env.elements['status'].link };
  fixture.start = (status) => {
    const xhr = { status, aborts: 0, abort: () => { xhr.aborts++; }, responseText: 'untrusted', getResponseHeader: () => '', responseURL: 'http://localhost:8080/investigate/search' };
    env.listeners['htmx:configRequest']({ detail: { parameters: {} }, preventDefault: () => {} });
    env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { parameters: {}, path: '/investigate/search' } } });
    return xhr;
  };
  return fixture;
}

test('htmx pin', () => {
  assert.strictEqual(sha256(HTMX_PATH), PIN);
});

test('app.js configRequest and beforeRequest', () => {
  const { sandbox, listeners } = makeEnv();
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), sandbox);

  // configRequest: htmx 2.0.11 passes e.detail.parameters directly
  const cfgEvent = { detail: { parameters: {} }, preventDefault: () => {} };
  listeners['htmx:configRequest'](cfgEvent);
  assert.strictEqual(cfgEvent.detail.parameters.generation, '2');
  assert.strictEqual(cfgEvent.detail.parameters.sequence, '2');
  const src = fs.readFileSync(HTMX_PATH, 'utf8');
  const m = src.match(/const\s+C\s*=\s*\{[^}]*\}/);
  assert.ok(m, 'pinned C declaration');
  assert.ok(m[0].includes('parameters:Mn(w)'), 'C uses parameters');
  assert.ok(!m[0].includes('requestConfig'), 'C has no requestConfig');

  // beforeRequest: actual shape {xhr, requestConfig:{parameters, path}}
  const xhr = { status: 200, getResponseHeader: (h) => {
    if (h === 'Content-Type') return 'text/html';
    if (h === 'X-Generation') return '2';
    if (h === 'X-Sequence') return '2';
    if (h === 'X-Fragment-Kind') return 'detail';
    if (h === 'X-Selection') return '100';
    if (h === 'X-Origin') return '100';
    return '';
  }, responseURL: 'http://localhost:8080/investigate/detail' };

  const brEvent = { detail: { xhr, requestConfig: { parameters: { id: '100' }, path: '/detail' } } };
  listeners['htmx:beforeRequest'](brEvent);
  // beforeSwap valid
  let swapPrevented = false;
  const bsEvent = { detail: { xhr }, preventDefault: () => { swapPrevented = true; } };
  listeners['htmx:beforeSwap'](bsEvent);
  assert.strictEqual(swapPrevented, false);

  // Stale sequence refused
  xhr.getResponseHeader = (h) => {
    if (h === 'Content-Type') return 'text/html';
    if (h === 'X-Generation') return '2';
    if (h === 'X-Sequence') return '3'; // stale
    if (h === 'X-Fragment-Kind') return 'detail';
    if (h === 'X-Selection') return '100';
    if (h === 'X-Origin') return '100';
    return '';
  };
  let stalePrevented = false;
  listeners['htmx:beforeSwap']({ detail: { xhr }, preventDefault: () => { stalePrevented = true; } });
  assert.strictEqual(stalePrevented, true);

  // Cross-origin refused
  xhr.getResponseHeader = (h) => {
    if (h === 'Content-Type') return 'text/html';
    if (h === 'X-Generation') return '2';
    if (h === 'X-Sequence') return '2';
    if (h === 'X-Fragment-Kind') return 'detail';
    if (h === 'X-Selection') return '999';
    if (h === 'X-Origin') return '100';
    return '';
  };
  let wrongSelPrevented = false;
  listeners['htmx:beforeSwap']({ detail: { xhr }, preventDefault: () => { wrongSelPrevented = true; } });
  assert.strictEqual(wrongSelPrevented, true);

  xhr.getResponseHeader = (h) => {
    if (h === 'Content-Type') return 'text/html';
    if (h === 'X-Generation') return '2';
    if (h === 'X-Sequence') return '2';
    if (h === 'X-Fragment-Kind') return 'detail';
    if (h === 'X-Selection') return '100';
    if (h === 'X-Origin') return '100';
    return '';
  };
  xhr.responseURL = 'http://evil.com/investigate/detail';
  let crossPrevented = false;
  listeners['htmx:beforeSwap']({ detail: { xhr }, preventDefault: () => { crossPrevented = true; } });
  assert.strictEqual(crossPrevented, true);
});

test('non-auth focus: current/stale/unknown', () => {
  const cases = [
    ['htmx:afterRequest', 500],
    ['htmx:timeout', 0],
    ['htmx:sendError', 0]
  ];
  for (const [ev, st] of cases) {
    const f = focusFixture();
    const A = f.start(st);
    const B = f.start(st);
    assert.strictEqual(A.aborts, 1);
    assert.strictEqual(B.aborts, 0);
    assert.strictEqual(f.focusCount(), 0);
    assert.strictEqual(f.elements['status'].textContent, 'Searching...');
    f.listeners[ev]({ detail: { xhr: A } });
    f.listeners[ev]({ detail: { xhr: { status: st, abort: () => {} } } });
    assert.strictEqual(f.focusCount(), 0);
    assert.strictEqual(B.aborts, 0);
    f.listeners[ev]({ detail: { xhr: B } });
    assert.strictEqual(f.focusCount(), 1);
    assert.strictEqual(B.aborts, 1);
    const want = ev === 'htmx:timeout'
      ? 'Query timed out. Narrow the time window, then run Search.'
      : 'Request failed. Retry manually.';
    assert.strictEqual(f.elements['status'].textContent, want);
    assert.strictEqual(f.elements['results-region'].innerHTML, '<div id="protected-results">data</div>');
    assert.strictEqual(f.elements['detail-region'].innerHTML, '<div id="protected-detail">data</div>');
  }
});

test('422, 410, and 504 tell the user what to do', () => {
  const cases = [
    [422, 'Query too broad. Narrow the time window, then run Search.'],
    [410, 'Results expired. Rerun query.'],
    [504, 'Query timed out. Narrow the time window, then run Search.']
  ];
  for (const [st, text] of cases) {
    const env = makeEnv();
    const cursor = { value: 'signed-cursor' };
    env.cursors.push(cursor);
    env.elements['status'].focus = () => {};
    vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);
    const xhr = {
      status: st,
      responseText: '<script>alert(1)</script>',
      abort: () => {},
      getResponseHeader: () => '',
      responseURL: 'http://localhost:8080/investigate/search'
    };
    env.listeners['htmx:configRequest']({ detail: { parameters: {} }, preventDefault: () => {} });
    env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { parameters: {}, path: '/investigate/search' } } });
    env.listeners['htmx:afterRequest']({ detail: { xhr } });
    assert.strictEqual(env.elements['status'].textContent, text);
    assert.ok(!String(env.elements['status'].textContent).includes('<script>'));
    assert.strictEqual(env.elements['results-region'].innerHTML, '');
    if (st === 410) {
      assert.strictEqual(cursor.value, '');
    } else {
      assert.strictEqual(cursor.value, 'signed-cursor');
      assert.strictEqual(env.elements['results-region'].getAttribute && env.elements['results-region'].stale, undefined);
    }
  }
});

test('auth denial: 401/403 fail closed, idempotent, no override', () => {
  for (const st of [401, 403]) {
    const f = focusFixture();
    const A = f.start(st);
    const B = f.start(500);
    assert.strictEqual(A.aborts, 1);
    f.listeners['htmx:afterRequest']({ detail: { xhr: A } });
    assert.strictEqual(f.focusCount(), 1);
    assert.strictEqual(f.elements['status'].textContent, 'Session expired. ');
    assert.strictEqual(f.link().href, '/login');
    assert.deepStrictEqual(f.sandbox.location.replaced, ['/login']);
    assert.strictEqual(f.elements['results-region'].innerHTML, '');
    assert.strictEqual(f.elements['detail-region'].innerHTML, '');
    assert.strictEqual(f.fields.csrf.value, '');
    assert.strictEqual(f.fields.source.value, '');
    assert.strictEqual(f.fields.from.value, '');
    assert.strictEqual(f.fields.to.value, '');
    assert.strictEqual(f.fields.severity.value, '');
    assert.strictEqual(f.fields.trace_id.value, '');
    assert.strictEqual(f.fields.term.value, '');
    let prevented = false;
    f.listeners['htmx:beforeSwap']({ detail: { xhr: B }, preventDefault: () => { prevented = true; } });
    assert.strictEqual(prevented, true);
    f.listeners['htmx:afterRequest']({ detail: { xhr: B } });
    f.listeners['htmx:timeout']({ detail: { xhr: B } });
    assert.strictEqual(f.focusCount(), 1);
    assert.strictEqual(B.aborts, 1);
    assert.strictEqual(f.elements['status'].textContent, 'Session expired. ');
    f.listeners['htmx:afterRequest']({ detail: { xhr: { status: 401, abort: () => {} } } });
    assert.strictEqual(f.focusCount(), 1);
    assert.deepStrictEqual(f.sandbox.location.replaced, ['/login']);
  }
});

test('htmx:beforeOnLoad 401 scrubs DOM, redirects once, and cancels htmx swap/redirect', () => {
  const f = focusFixture();
  const xhr = f.start(401);
  let prevented = false;
  f.listeners['htmx:beforeOnLoad']({ detail: { xhr }, preventDefault: () => { prevented = true; } });
  assert.strictEqual(prevented, true);
  assert.strictEqual(f.elements['results-region'].innerHTML, '');
  assert.strictEqual(f.elements['detail-region'].innerHTML, '');
  assert.strictEqual(f.fields.csrf.value, '');
  assert.deepStrictEqual(f.sandbox.location.replaced, ['/login']);
  // Subsequent htmx:afterRequest is idempotent and does not redirect a second time.
  f.listeners['htmx:afterRequest']({ detail: { xhr } });
  assert.strictEqual(f.focusCount(), 1);
  assert.deepStrictEqual(f.sandbox.location.replaced, ['/login']);
});

test('status notices hit the live node', () => {
  const env = makeEnv();
  env.elements['status'].focus = () => {};
  env.elements['status'].setAttribute = () => {};
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);
  const live = {
    textContent: 'Results',
    focusCount: 0,
    focus() { this.focusCount++; },
    setAttribute() {},
    appendChild(el) { this.link = el; }
  };
  env.elements['status'] = live;
  function fire(status, notice) {
    const xhr = {
      status,
      responseText: '<script>alert(1)</script>',
      abort() {},
      getResponseHeader: (h) => (h === 'X-Notice' ? notice : ''),
      responseURL: 'http://localhost:8080/investigate/search'
    };
    env.listeners['htmx:configRequest']({ detail: { parameters: {} }, preventDefault() {} });
    env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { parameters: {}, path: '/investigate/search' } } });
    let prevented = false;
    env.listeners['htmx:beforeSwap']({ detail: { xhr }, preventDefault() { prevented = true; } });
    env.listeners['htmx:afterRequest']({ detail: { xhr } });
    return prevented;
  }
  assert.strictEqual(fire(422, ''), true);
  assert.strictEqual(live.textContent, 'Query too broad. Narrow the time window, then run Search.');
  assert.ok(live.focusCount >= 1);
  assert.ok(!live.textContent.includes('<script>'));
  assert.strictEqual(fire(410, ''), true);
  assert.strictEqual(live.textContent, 'Results expired. Rerun query.');
  assert.strictEqual(fire(504, ''), true);
  assert.strictEqual(live.textContent, 'Query timed out. Narrow the time window, then run Search.');
  assert.strictEqual(fire(503, ''), true);
  assert.strictEqual(live.textContent, 'Service busy. Wait, then run Search again.');
  assert.strictEqual(fire(400, 'invalid_query'), true);
  assert.strictEqual(live.textContent, 'Query is invalid');
  assert.strictEqual(fire(400, 'unsupported_path'), true);
  assert.strictEqual(live.textContent, 'Attribute path not supported');
  assert.strictEqual(fire(404, 'row_expired'), true);
  assert.strictEqual(live.textContent, 'Row expired. Rerun query. This row is past the retention window.');
  assert.strictEqual(fire(404, 'not_found'), true);
  assert.strictEqual(live.textContent, 'Event not found');
  assert.strictEqual(fire(400, 'constructor'), true);
  assert.strictEqual(live.textContent, 'Request failed. Retry manually.');
  assert.strictEqual(fire(400, 'toString'), true);
  assert.strictEqual(live.textContent, 'Request failed. Retry manually.');
  const kept = live.textContent;
  env.listeners['htmx:afterRequest']({
    detail: {
      xhr: {
        status: 400,
        abort() {},
        getResponseHeader: () => 'invalid_query',
        responseURL: 'http://localhost:8080/investigate/search'
      }
    }
  });
  assert.strictEqual(live.textContent, kept);
  const net = {
    status: 0,
    abort() {},
    getResponseHeader: () => '',
    responseURL: 'http://localhost:8080/investigate/search'
  };
  env.listeners['htmx:configRequest']({ detail: { parameters: {} }, preventDefault() {} });
  env.listeners['htmx:beforeRequest']({ detail: { xhr: net, requestConfig: { parameters: {}, path: '/investigate/search' } } });
  env.listeners['htmx:sendError']({ detail: { xhr: net } });
  assert.strictEqual(live.textContent, 'Request failed. Retry manually.');
  assert.strictEqual(fire(401, ''), true);
  assert.strictEqual(live.textContent, 'Session expired. ');
  assert.strictEqual(live.link.href, '/login');
  assert.strictEqual(live.link.textContent, 'Sign in');
});

test('notice focus survives a late results settle', () => {
  const env = makeEnv();
  let focused = '';
  env.elements['status'].focus = () => { focused = 'status'; };
  env.elements['results-heading'].focus = () => { focused = 'results-heading'; };
  env.elements['detail-heading'].focus = () => { focused = 'detail-heading'; };
  env.elements['event-7-open'] = { focus() { focused = 'event-7-open'; } };
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);
  function header(kind, origin) {
    return (h) => {
      if (h === 'X-Fragment-Kind') return kind;
      if (h === 'X-Origin') return origin;
      return '';
    };
  }
  env.listeners['htmx:afterSwap']({ detail: { xhr: { getResponseHeader: header('results', '') } } });
  assert.strictEqual(focused, 'results-heading');
  const xhr = {
    status: 422,
    abort() {},
    getResponseHeader: () => '',
    responseURL: 'http://localhost:8080/investigate/search'
  };
  env.listeners['htmx:configRequest']({ detail: { parameters: {} }, preventDefault() {} });
  env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { parameters: {}, path: '/investigate/search' } } });
  env.listeners['htmx:afterRequest']({ detail: { xhr } });
  assert.strictEqual(focused, 'status');
  env.elements['results-heading'].focus();
  assert.strictEqual(focused, 'results-heading');
  env.listeners['htmx:afterSettle']({});
  assert.strictEqual(focused, 'status');
  env.listeners['htmx:afterSwap']({ detail: { xhr: { getResponseHeader: header('results', '7') } } });
  assert.strictEqual(focused, 'event-7-open');
  env.listeners['htmx:afterSettle']({});
  assert.strictEqual(focused, 'event-7-open');
});

test('submit disables the submitter after the turn', () => {
  const env = makeEnv();
  const docListeners = {};
  env.sandbox.document.addEventListener = (ev, cb) => { docListeners[ev] = cb; };
  const timers = [];
  env.sandbox.setTimeout = (fn) => { timers.push(fn); };
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);
  const first = { tagName: 'BUTTON', disabled: false, setAttribute() {}, isConnected: true };
  const clicked = { tagName: 'BUTTON', disabled: false, busy: false, setAttribute() { this.busy = true; }, isConnected: true };
  docListeners.submit({
    target: { tagName: 'FORM', querySelector: () => first },
    submitter: clicked
  });
  assert.strictEqual(clicked.disabled, false);
  assert.strictEqual(first.disabled, false);
  assert.strictEqual(timers.length, 1);
  timers[0]();
  assert.strictEqual(clicked.disabled, true);
  assert.strictEqual(clicked.busy, true);
  assert.strictEqual(first.disabled, false);
});

function liveEnv(setup) {
  const elements = {};
  const listeners = { capture: {}, bubble: {} };
  const htmxListeners = {};
  const processed = [];
  function walk(n, fn) {
    for (const c of n.children || []) {
      fn(c);
      walk(c, fn);
    }
  }
  function match(n, sel) {
    if (sel === 'li') return n.tag === 'li';
    if (sel === '#live-batch') return n.id === 'live-batch';
    if (sel === '.live-filter') return n.className === 'live-filter';
    const idm = /^li\[data-ingest-id="([0-9]+)"\]$/.exec(sel);
    if (idm) return n.tag === 'li' && n.attrs['data-ingest-id'] === idm[1];
    const named = /^input\[name=(.+)\]$/.exec(sel);
    if (named) return n.tag === 'input' && n.name === named[1];
    const selected = /^select\[name=(.+)\]$/.exec(sel);
    if (selected) return n.tag === 'select' && n.name === selected[1];
    return false;
  }
  function make(tag, id) {
    const node = {
      tag, id: id || '', hidden: false, value: '', textContent: '', className: '',
      type: '', name: '', scrollTop: 0, children: [], parent: null, attrs: {}, options: [],
      setAttribute(k, v) { this.attrs[k] = String(v); },
      getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
      removeAttribute(k) { delete this.attrs[k]; },
      appendChild(child) {
        if (child.parent) child.parent.removeChild(child);
        child.parent = this;
        this.children.push(child);
        if (child.id) elements[child.id] = child;
        return child;
      },
      insertBefore(child, ref) {
        if (child.parent) child.parent.removeChild(child);
        child.parent = this;
        const at = ref ? this.children.indexOf(ref) : 0;
        this.children.splice(at < 0 ? this.children.length : at, 0, child);
        if (child.id) elements[child.id] = child;
        return child;
      },
      removeChild(child) {
        const at = this.children.indexOf(child);
        if (at >= 0) this.children.splice(at, 1);
        if (child.parent === this) child.parent = null;
        return child;
      },
      remove() {
        if (this.parent) this.parent.removeChild(this);
        if (this.id && elements[this.id] === this) delete elements[this.id];
      },
      querySelector(sel) { return this.querySelectorAll(sel)[0] || null; },
      querySelectorAll(sel) {
        const out = [];
        walk(this, (n) => { if (match(n, sel)) out.push(n); });
        return out;
      },
      focus() { this.focused = (this.focused || 0) + 1; }
    };
    Object.defineProperty(node, 'firstChild', { get() { return this.children[0] || null; } });
    Object.defineProperty(node, 'lastChild', { get() { return this.children[this.children.length - 1] || null; } });
    Object.defineProperty(node, 'innerHTML', {
      get() { return ''; },
      set(v) { if (v === '') this.children.length = 0; }
    });
    if (node.id) elements[node.id] = node;
    return node;
  }
  const transport = make('div', 'live-transport');
  const resultsRegion = make('div', 'results-region');
  resultsRegion.setAttribute('data-live-eligible', '1');
  resultsRegion.setAttribute('data-paged', '0');
  const status = make('span', 'live-status');
  const countEl = make('span', 'results-count');
  countEl.hidden = true;
  const tableHead = make('div', 'results-table-head');
  tableHead.hidden = true;
  const rows = make('ul', 'results-rows');
  rows.hidden = true;
  const footer = make('div', 'results-footer');
  footer.hidden = true;
  const empty = make('div', 'results-empty');
  const detailRegion = make('div', 'detail-region');
  const incoming = make('div', 'live-incoming');
  const form = make('form', 'live-form');
  const filters = make('form', 'filters');
  const timeSelect = make('select', 'time-select');
  timeSelect.name = 'preset';
  timeSelect.value = '15m';
  filters.appendChild(timeSelect);
  const client = make('input', 'live-client');
  const gen = make('input', 'live-gen');
  gen.value = '1';
  make('input', 'live-cursor-received').value = '0';
  make('input', 'live-cursor-id').value = '0';
  const asOf = make('input', 'live-as-of');
  asOf.value = '0';
  make('input', 'live-severity').value = '1';
  const pause = make('button', 'btn-live-pause');
  pause.hidden = true;
  const resume = make('button', 'btn-live-resume');
  resume.hidden = true;
  make('button', 'btn-live-reconnect').hidden = true;
  make('a', 'btn-search-gap').hidden = true;
  make('div', 'live-ack');
  resultsRegion.appendChild(status);
  resultsRegion.appendChild(countEl);
  resultsRegion.appendChild(tableHead);
  resultsRegion.appendChild(rows);
  resultsRegion.appendChild(footer);
  resultsRegion.appendChild(empty);
  transport.appendChild(form);
  transport.appendChild(incoming);
  const doc = {
    visibilityState: 'visible',
    getElementById: (id) => elements[id] || null,
    querySelector: () => null,
    querySelectorAll: () => [],
    createElement: (tag) => make(tag, ''),
    addEventListener(ev, cb, capture) {
      const bag = capture ? listeners.capture : listeners.bubble;
      (bag[ev] = bag[ev] || []).push(cb);
    }
  };
  const kicks = [];
  const sandbox = {
    document: doc,
    window: { addEventListener() {}, location: { origin: 'http://localhost:8080' } },
    htmx: {
      on: (ev, cb) => { htmxListeners[ev] = cb; },
      process: (node) => { processed.push(node); },
      remove: (node) => { if (node && node.remove) node.remove(); },
      trigger: (el, name) => { kicks.push(name); }
    },
    WeakMap, WeakSet, URL, Uint8Array,
    location: { origin: 'http://localhost:8080' },
    console: { log() {} },
    crypto: { getRandomValues(buf) { for (let i = 0; i < buf.length; i++) buf[i] = i + 1; return buf; } },
    setTimeout(fn) { sandbox.timers.push(fn); return sandbox.timers.length; },
    clearTimeout() {}
  };
  sandbox.timers = [];
  if (typeof setup === 'function') setup({ elements, doc, make, filters, resultsRegion, form, timeSelect });
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), sandbox);
  function fire(ev, target) {
    const e = { target, preventDefault() { e.defaultPrevented = true; } };
    for (const cb of listeners.capture[ev] || []) cb(e);
    for (const cb of listeners.bubble[ev] || []) cb(e);
    return e;
  }
  function xhr(headers) {
    return {
      status: 200,
      responseURL: 'http://localhost:8080/investigate/live',
      headers: Object.assign({ 'Content-Type': 'text/html', 'X-Live-Gen': gen.value }, headers || {}),
      getResponseHeader(name) { return this.headers[name] || ''; },
      abort() { this.aborted = true; }
    };
  }
  function request(path, intent, req) {
    let prevented = false;
    htmxListeners['htmx:configRequest']({
      detail: { path, parameters: { intent } },
      preventDefault() { prevented = true; }
    });
    htmxListeners['htmx:beforeRequest']({
      detail: { xhr: req, requestConfig: { path, parameters: { intent } } },
      preventDefault() { prevented = true; }
    });
    return prevented;
  }
  function batch(ids, idle, cursor) {
    incoming.innerHTML = '';
    const root = make('div', 'live-batch');
    root.setAttribute('data-cursor-received', cursor.recv);
    root.setAttribute('data-cursor-id', cursor.id);
    root.setAttribute('data-idle', idle ? '1' : '0');
    const ul = make('ul', '');
    root.appendChild(ul);
    for (const id of ids) {
      const li = make('li', '');
      li.setAttribute('data-ingest-id', String(id));
      ul.appendChild(li);
    }
    incoming.appendChild(root);
  }
  return {
    elements, doc, htmxListeners, processed, fire, sandbox, rows, status, pause, resume,
    client, gen, incoming, filters, form, xhr, request, batch, kicks, asOf,
    resultsRegion, detailRegion, timeSelect, tableHead, footer, empty, countEl
  };
}

test('main view auto-starts live, reveals empty table, backs off, pauses, dedups and prunes', () => {
  const env = liveEnv();
  assert.strictEqual(env.client.value.length, 16);
  assert.ok(env.elements['live-start-trigger'], 'auto start trigger mounted on init');
  assert.ok(env.kicks.includes('live-start-now'), 'auto start triggered on init');

  const start = env.xhr();
  assert.strictEqual(env.request('/investigate/live', 'start', start), false);
  env.elements['live-ack'].textContent = 'Live: Receiving';
  env.elements['live-ack'].setAttribute('data-state', 'receiving');
  env.elements['live-ack'].setAttribute('data-cursor-received', '100');
  env.elements['live-ack'].setAttribute('data-cursor-id', '9');
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: start, target: { id: 'live-ack' } } });
  assert.strictEqual(env.elements['live-start-trigger'], undefined);
  const trig = env.elements['live-trigger'];
  assert.ok(trig, 'trigger mounted');
  assert.strictEqual(trig.getAttribute('hx-trigger'), 'every 1000ms, live-now');
  assert.strictEqual(trig.getAttribute('hx-sync'), '#live-trigger:drop');
  assert.strictEqual(trig.getAttribute('hx-vals'), '{"intent":"poll"}');
  assert.strictEqual(env.status.textContent, 'Live: Receiving');
  assert.strictEqual(env.pause.hidden, false);

  env.batch([7, 7], false, { recv: '100', id: '11' });
  const one = env.xhr({ 'X-Live-Cursor-Received': '100', 'X-Live-Cursor-Id': '11', 'X-Live-Idle': '0' });
  assert.strictEqual(env.request('/investigate/live', 'poll', one), false);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: one, target: { id: 'live-incoming' } } });
  assert.strictEqual(env.rows.children.length, 1);
  assert.strictEqual(env.rows.hidden, false);
  assert.strictEqual(env.tableHead.hidden, false);
  assert.strictEqual(env.footer.hidden, false);
  assert.strictEqual(env.empty.hidden, true);
  assert.strictEqual(env.countEl.hidden, false);
  assert.strictEqual(env.countEl.textContent, 'Showing 1 · newest first');
  assert.strictEqual(env.elements['live-cursor-id'].value, '11');

  env.rows.children.length = 0;
  const ids = [];
  for (let n = 1; n <= 1005; n++) ids.push(n);
  env.batch(ids, false, { recv: '100', id: '2000' });
  const many = env.xhr({ 'X-Live-Cursor-Received': '100', 'X-Live-Cursor-Id': '2000', 'X-Live-Idle': '0' });
  env.request('/investigate/live', 'poll', many);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: many, target: { id: 'live-incoming' } } });
  assert.strictEqual(env.rows.children.length, 1000);
  assert.strictEqual(env.rows.firstChild.getAttribute('data-ingest-id'), '1005');
  assert.strictEqual(env.rows.lastChild.getAttribute('data-ingest-id'), '6');

  env.batch([], true, { recv: '100', id: '2000' });
  const idle = env.xhr({ 'X-Live-Idle': '1', 'X-Live-Cursor-Received': '100', 'X-Live-Cursor-Id': '2000' });
  env.request('/investigate/live', 'poll', idle);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: idle, target: { id: 'live-incoming' } } });
  assert.strictEqual(env.elements['live-trigger'].getAttribute('hx-trigger'), 'every 2000ms, live-now');
  const idleAgain = env.xhr({ 'X-Live-Idle': '1', 'X-Live-Caught': '1', 'X-Live-Cursor-Received': '100', 'X-Live-Cursor-Id': '2000' });
  env.request('/investigate/live', 'poll', idleAgain);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: idleAgain, target: { id: 'live-incoming' } } });
  assert.strictEqual(env.elements['live-trigger'].getAttribute('data-every'), '2000');

  env.doc.visibilityState = 'hidden';
  env.fire('visibilitychange', env.doc);
  assert.strictEqual(env.elements['live-trigger'], undefined);
  assert.strictEqual(env.status.textContent, 'Live: Paused');
  env.doc.visibilityState = 'visible';
  env.fire('visibilitychange', env.doc);
  assert.ok(env.elements['live-trigger'].getAttribute('hx-vals').includes('resume'));
  env.batch([1006], false, { recv: '100', id: '2001' });
  const back = env.xhr({ 'X-Live-Idle': '0', 'X-Live-Cursor-Received': '100', 'X-Live-Cursor-Id': '2001' });
  env.request('/investigate/live', 'resume', back);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: back, target: { id: 'live-incoming' } } });
  assert.ok(env.elements['live-trigger'].getAttribute('hx-vals').includes('resume'));

  env.rows.scrollTop = 40;
  env.fire('scroll', env.rows);
  assert.strictEqual(env.elements['live-trigger'], undefined);
  assert.strictEqual(env.status.textContent, 'Live: Paused');
  assert.strictEqual(env.resume.hidden, false);
  env.rows.scrollTop = 0;
  env.fire('scroll', env.rows);
  assert.ok(env.elements['live-trigger']);
  env.fire('click', env.elements['btn-live-pause']);
  assert.strictEqual(env.status.textContent, 'Live: Paused');
  assert.strictEqual(env.pause.hidden, true);
  assert.strictEqual(env.resume.hidden, false);
  assert.strictEqual(env.elements['live-trigger'], undefined);
});

test('a short page polls again and a finished request does not stick', () => {
  const env = liveEnv();
  const start = env.xhr();
  assert.strictEqual(env.request('/investigate/live', 'start', start), false);
  env.elements['live-ack'].textContent = 'Live: Receiving';
  env.elements['live-ack'].setAttribute('data-state', 'receiving');
  env.elements['live-ack'].setAttribute('data-cursor-received', '10');
  env.elements['live-ack'].setAttribute('data-cursor-id', '1');
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: start, target: { id: 'live-ack' } } });

  env.batch([8], false, { recv: '40', id: '8' });
  const behind = env.xhr({
    'X-Live-Idle': '0',
    'X-Live-Caught': '0',
    'X-Live-As-Of': '4242',
    'X-Live-Cursor-Received': '40',
    'X-Live-Cursor-Id': '8'
  });
  behind.readyState = 1;
  assert.strictEqual(env.request('/investigate/live', 'poll', behind), false);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: behind, target: { id: 'live-incoming' } } });
  assert.ok(env.kicks.includes('live-now'));
  assert.strictEqual(env.asOf.value, '4242');
  assert.strictEqual(env.elements['live-trigger'].getAttribute('data-every'), '1000');

  const stuck = env.xhr({});
  stuck.readyState = 1;
  assert.strictEqual(env.request('/investigate/live', 'poll', stuck), false);
  stuck.readyState = 4;
  const next = env.xhr({});
  next.readyState = 1;
  assert.strictEqual(env.request('/investigate/live', 'poll', next), false);

  env.fire('click', env.elements['btn-live-pause']);
  env.htmxListeners['htmx:sendError']({ detail: { xhr: next } });
  assert.strictEqual(env.status.textContent, 'Live: Paused');
  env.fire('click', env.elements['btn-live-resume']);
  const resumed = env.xhr({});
  resumed.readyState = 1;
  assert.strictEqual(env.request('/investigate/live', 'resume', resumed), false);
});

test('custom window and older pages pause live as historical and resume returns to 15m', () => {
  const env = liveEnv();
  const start = env.xhr();
  env.request('/investigate/live', 'start', start);
  env.elements['live-ack'].textContent = 'Live: Receiving';
  env.elements['live-ack'].setAttribute('data-state', 'receiving');
  env.elements['live-ack'].setAttribute('data-cursor-received', '100');
  env.elements['live-ack'].setAttribute('data-cursor-id', '9');
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: start, target: { id: 'live-ack' } } });
  assert.ok(env.elements['live-trigger']);

  // Simulate search switching to custom historical window.
  env.timeSelect.value = 'custom';
  env.resultsRegion.setAttribute('data-live-eligible', '0');
  const searchXhr = {
    status: 200,
    responseURL: 'http://localhost:8080/investigate/search',
    getResponseHeader(h) {
      if (h === 'Content-Type') return 'text/html';
      if (h === 'X-Fragment-Kind') return 'results';
      return '';
    }
  };
  env.request('/investigate/search', 'filter', searchXhr);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: searchXhr } });
  assert.strictEqual(env.elements['live-trigger'], undefined);
  assert.strictEqual(env.status.textContent, 'Live: Paused (historical)');
  assert.strictEqual(env.resume.hidden, false);

  // Clicking Resume switches preset back to 15m and triggers search.
  let searchClicks = 0;
  const searchBtn = env.doc.createElement('button');
  searchBtn.id = 'btn-search-implicit';
  searchBtn.click = () => { searchClicks++; };
  env.elements['btn-search-implicit'] = searchBtn;
  env.fire('click', env.resume);
  assert.strictEqual(env.timeSelect.value, '15m');
  assert.strictEqual(searchClicks, 1);

  // User pauses live, then navigates to an Older page (data-paged=1):
  // hold must transition to historical so Resume runs a fresh page-1 search
  // instead of streaming live rows onto page 2.
  env.resultsRegion.setAttribute('data-live-eligible', '1');
  env.resultsRegion.setAttribute('data-paged', '0');
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: searchXhr } });
  assert.ok(env.elements['live-trigger']);
  env.fire('click', env.pause);
  assert.strictEqual(env.status.textContent, 'Live: Paused');
  assert.strictEqual(env.elements['live-trigger'], undefined);

  env.resultsRegion.setAttribute('data-paged', '1');
  env.resultsRegion.setAttribute('data-live-eligible', '0');
  const olderXhr = {
    status: 200,
    responseURL: 'http://localhost:8080/investigate/search',
    getResponseHeader(h) {
      if (h === 'Content-Type') return 'text/html';
      if (h === 'X-Fragment-Kind') return 'results';
      return '';
    }
  };
  env.request('/investigate/search', 'search', olderXhr);
  env.htmxListeners['htmx:afterSwap']({ detail: { xhr: olderXhr } });
  assert.strictEqual(env.status.textContent, 'Live: Paused (historical)');
  assert.strictEqual(env.resume.hidden, false);
  env.fire('click', env.resume);
  assert.strictEqual(searchClicks, 2);
  assert.strictEqual(env.elements['live-trigger'], undefined);
});

test('filter term edits swap only filters-form without touching results or live', () => {
  const env = makeEnv();
  env.elements['results-region'].innerHTML = '<ul id="kept-results"></ul>';
  env.elements['detail-region'].innerHTML = '<section id="kept-detail"></section>';
  env.elements['status'].textContent = 'Results';
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);
  const xhr = {
    status: 200,
    responseURL: 'http://localhost:8080/investigate/search',
    getResponseHeader(h) {
      if (h === 'Content-Type') return 'text/html';
      if (h === 'X-Generation') return '2';
      if (h === 'X-Sequence') return '2';
      if (h === 'X-Fragment-Kind') return 'filters-form';
      return '';
    }
  };
  env.listeners['htmx:configRequest']({ detail: { parameters: { intent: 'add_term' }, path: '/investigate/search' }, preventDefault() {} });
  env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { parameters: { intent: 'add_term' }, path: '/investigate/search' } } });
  assert.strictEqual(env.elements['status'].textContent, 'Results');
  let prevented = false;
  env.listeners['htmx:beforeSwap']({ detail: { xhr }, preventDefault() { prevented = true; } });
  assert.strictEqual(prevented, false);
  env.listeners['htmx:afterSwap']({ detail: { xhr } });
  assert.strictEqual(env.elements['results-region'].innerHTML, '<ul id="kept-results"></ul>');
  assert.strictEqual(env.elements['detail-region'].innerHTML, '<section id="kept-detail"></section>');
});

test('live auto-start freezes trace_id filter into live-form', () => {
  const env = liveEnv(({ doc, elements, filters }) => {
    const traceInput = doc.createElement('input');
    traceInput.id = 'f-trace-id';
    traceInput.name = 'trace_id';
    traceInput.value = '4bf92f3577b34da6a3ce929d0e0e4736';
    filters.appendChild(traceInput);
    elements['f-trace-id'] = traceInput;
  });

  const frozen = env.form.querySelectorAll('input[name=trace_id]');
  assert.strictEqual(frozen.length, 1);
  assert.strictEqual(frozen[0].value, '4bf92f3577b34da6a3ce929d0e0e4736');
  assert.strictEqual(frozen[0].className, 'live-filter');
});

test('clearProtected scrubs all protected forms and live-filter inputs', () => {
  const winListeners = {};
  const liveFilter1 = { className: 'live-filter', name: 'term', value: 'secret-term', removed: false, remove() { this.removed = true; } };
  const liveFilter2 = { className: 'live-filter', name: 'source', value: 'src_demo_api', removed: false, remove() { this.removed = true; } };
  function mkForm(fields, extras) {
    return {
      tagName: 'FORM',
      querySelector(sel) {
        for (const [k, v] of Object.entries(fields)) {
          if (sel === `input[name="${k}"]` || sel === `[name="${k}"]`) return v;
        }
        return null;
      },
      querySelectorAll(sel) {
        if (sel === '.live-filter') return extras || [];
        const out = [];
        for (const [k, v] of Object.entries(fields)) {
          if (sel === `[name="${k}"]`) out.push(v);
        }
        return out;
      }
    };
  }
  const f1Fields = { csrf: { value: 'csrf1' }, term: { value: 'sensitive1' }, cursor: { value: 'cur1' } };
  const f2Fields = { csrf: { value: 'csrf2' }, view: { value: 'saved_ops' } };
  const f3Fields = { csrf: { value: 'csrf3' }, severity: { value: '17' } };
  const form1 = mkForm(f1Fields, []);
  const form2 = mkForm(f2Fields, []);
  const form3 = mkForm(f3Fields, [liveFilter1, liveFilter2]);

  const env = makeEnv();
  env.elements['investigation'] = {
    querySelector: () => form1,
    querySelectorAll: (sel) => (sel === 'form' ? [form1, form2, form3] : [])
  };
  env.sandbox.document.querySelectorAll = (sel) => {
    if (sel === 'form') return [form1, form2, form3];
    if (sel === '.live-filter') return [liveFilter1, liveFilter2];
    return [];
  };
  env.sandbox.window.addEventListener = (ev, cb) => { winListeners[ev] = cb; };
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);

  assert.strictEqual(typeof winListeners.pagehide, 'function');
  winListeners.pagehide();

  assert.strictEqual(f1Fields.csrf.value, '');
  assert.strictEqual(f1Fields.term.value, '');
  assert.strictEqual(f1Fields.cursor.value, '');
  assert.strictEqual(f2Fields.csrf.value, '');
  assert.strictEqual(f2Fields.view.value, '');
  assert.strictEqual(f3Fields.csrf.value, '');
  assert.strictEqual(f3Fields.severity.value, '');
  assert.strictEqual(liveFilter1.value, '');
  assert.strictEqual(liveFilter1.removed, true);
  assert.strictEqual(liveFilter2.value, '');
  assert.strictEqual(liveFilter2.removed, true);
});

test('live auto-start freezes hidden exact_severity, exclude_term, and query bar into live-form', () => {
  const env = liveEnv(({ doc, elements, filters }) => {
    const sevHidden = doc.createElement('input');
    sevHidden.type = 'hidden';
    sevHidden.name = 'exact_severity';
    sevHidden.value = '17';
    filters.appendChild(sevHidden);
    const exTerm = doc.createElement('input');
    exTerm.name = 'exclude_term';
    exTerm.value = 'healthcheck';
    filters.appendChild(exTerm);
    const qb = doc.createElement('input');
    qb.id = 'f-query-bar';
    qb.name = 'q';
    qb.value = 'http.status>=500 -healthcheck';
    filters.appendChild(qb);
    elements['f-query-bar'] = qb;
  });

  const frozenSev = env.form.querySelectorAll('input[name=exact_severity]');
  assert.strictEqual(frozenSev.length, 1);
  assert.strictEqual(frozenSev[0].value, '17');
  const frozenEx = env.form.querySelectorAll('input[name=exclude_term]');
  assert.strictEqual(frozenEx.length, 1);
  assert.strictEqual(frozenEx[0].value, 'healthcheck');
  const frozenQ = env.form.querySelectorAll('input[name=q]');
  assert.strictEqual(frozenQ.length, 1);
  assert.strictEqual(frozenQ[0].value, 'http.status>=500 -healthcheck');
});

test('admin.js scrubs minted token value and csrf on pagehide and reloads on persisted pageshow', () => {
  const ADMIN_JS_PATH = 'internal/server/web/admin.js';
  const winListeners = {};
  const mintedVal = { textContent: 'deadbeef'.repeat(8) };
  let boxRemoved = false;
  const mintedBox = {
    parentNode: {
      removeChild(node) {
        if (node === mintedBox) boxRemoved = true;
      }
    }
  };
  const csrfInput = { value: 'csrf-admin-tok' };
  let reloaded = false;
  const sandbox = {
    document: {
      getElementById(id) {
        if (id === 'minted-token-value') return mintedVal;
        if (id === 'minted-token') return mintedBox;
        return null;
      },
      querySelectorAll(sel) {
        if (sel === 'form') {
          return [{
            querySelectorAll(s) { return s === 'input[name="csrf"]' ? [csrfInput] : []; }
          }];
        }
        return [];
      }
    },
    window: {
      addEventListener(ev, cb) { winListeners[ev] = cb; },
      location: { reload() { reloaded = true; } }
    }
  };
  vm.runInNewContext(fs.readFileSync(ADMIN_JS_PATH, 'utf8'), sandbox);

  assert.strictEqual(typeof winListeners.pagehide, 'function');
  assert.strictEqual(typeof winListeners.pageshow, 'function');

  winListeners.pagehide();
  assert.strictEqual(mintedVal.textContent, '');
  assert.strictEqual(boxRemoved, true);
  assert.strictEqual(csrfInput.value, '');

  winListeners.pageshow({ persisted: false });
  assert.strictEqual(reloaded, false);
  winListeners.pageshow({ persisted: true });
  assert.strictEqual(reloaded, true);
});

test('admin.js polls /admin/updates/status while updating and navigates once version changes', async () => {
  const ADMIN_JS_PATH = 'internal/server/web/admin.js';
  const timers = [];
  let navigatedTo = '';
  let pollCount = 0;
  const waitMsg = { textContent: 'waiting' };
  const waitCard = {
    getAttribute(attr) {
      return attr === 'data-from-version' ? 'v0.11.0' : '';
    },
    querySelector(sel) {
      return sel === '[data-update-wait-msg]' ? waitMsg : null;
    }
  };
  const sandbox = {
    Date,
    fetch(url) {
      assert.strictEqual(url, '/admin/updates/status');
      pollCount++;
      if (pollCount === 1) {
        return Promise.reject(new Error('restarting'));
      }
      return Promise.resolve({
        ok: true,
        json() {
          return Promise.resolve({ version: 'v0.12.0', updating: false });
        }
      });
    },
    document: {
      getElementById() { return null; },
      querySelectorAll(sel) {
        return sel === '[data-update-wait]' ? [waitCard] : [];
      }
    },
    window: {
      addEventListener() {},
      fetch: true,
      setTimeout(fn) { timers.push(fn); return timers.length; },
      location: { assign(u) { navigatedTo = u; } }
    }
  };
  sandbox.window.fetch = sandbox.fetch;
  vm.runInNewContext(fs.readFileSync(ADMIN_JS_PATH, 'utf8'), sandbox);

  assert.strictEqual(timers.length, 1);
  timers.shift()(); // first poll fails (service restarting)
  await new Promise((r) => setTimeout(r, 0));
  assert.strictEqual(pollCount, 1);
  assert.strictEqual(navigatedTo, '');
  assert.strictEqual(timers.length, 1);

  timers.shift()(); // second poll sees v0.12.0
  await new Promise((r) => setTimeout(r, 0));
  assert.strictEqual(pollCount, 2);
  assert.strictEqual(navigatedTo, '/admin/updates');
});

test('keyboard navigation j/k/Escape and editable target suppression', () => {
  const env = makeEnv();
  const docListeners = {};
  const doc = env.sandbox.document;
  doc.activeElement = null;
  doc.addEventListener = (ev, cb) => {
    (docListeners[ev] = docListeners[ev] || []).push(cb);
  };

  function makeBtn(id) {
    const b = {
      id,
      tagName: 'BUTTON',
      isConnected: true,
      focusCount: 0,
      focus() {
        this.focusCount++;
        doc.activeElement = b;
      }
    };
    env.elements[id] = b;
    return b;
  }

  const b1 = makeBtn('event-1-open');
  const b2 = makeBtn('event-2-open');
  const b3 = makeBtn('event-3-open');
  const region = env.elements['results-region'];
  region.attrs = {};
  region.setAttribute = (k, v) => { region.attrs[k] = String(v); };
  region.removeAttribute = (k) => { delete region.attrs[k]; };
  region.querySelectorAll = (sel) => (sel === 'button[id$="-open"]' ? [b1, b2, b3] : []);

  const detail = env.elements['detail-region'];
  detail.attrs = {};
  detail.getAttribute = (k) => (Object.prototype.hasOwnProperty.call(detail.attrs, k) ? detail.attrs[k] : null);
  detail.innerHTML = '';

  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);

  function press(key, opts) {
    const ev = Object.assign({
      key,
      target: { tagName: 'BODY' },
      ctrlKey: false,
      metaKey: false,
      altKey: false,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; }
    }, opts || {});
    for (const cb of docListeners.keydown || []) cb(ev);
    return ev;
  }

  // j from outside focuses first row, then advances and clamps at last row.
  assert.strictEqual(press('j').defaultPrevented, true);
  assert.strictEqual(doc.activeElement, b1);
  assert.strictEqual(press('j').defaultPrevented, true);
  assert.strictEqual(doc.activeElement, b2);
  assert.strictEqual(press('j').defaultPrevented, true);
  assert.strictEqual(doc.activeElement, b3);
  assert.strictEqual(press('j').defaultPrevented, true);
  assert.strictEqual(doc.activeElement, b3);

  // k moves backwards and clamps at first row.
  assert.strictEqual(press('k').defaultPrevented, true);
  assert.strictEqual(doc.activeElement, b2);
  assert.strictEqual(press('k').defaultPrevented, true);
  assert.strictEqual(doc.activeElement, b1);
  assert.strictEqual(press('k').defaultPrevented, true);
  assert.strictEqual(doc.activeElement, b1);

  // Input/textarea/select/contentEditable and modifier keys are suppressed.
  doc.activeElement = b1;
  for (const target of [
    { tagName: 'INPUT' },
    { tagName: 'TEXTAREA' },
    { tagName: 'SELECT' },
    { tagName: 'DIV', isContentEditable: true },
    { tagName: 'DIV', getAttribute: (k) => (k === 'contenteditable' ? 'true' : null) }
  ]) {
    const ev = press('j', { target });
    assert.strictEqual(ev.defaultPrevented, false);
    assert.strictEqual(doc.activeElement, b1);
  }
  for (const mod of [{ ctrlKey: true }, { metaKey: true }, { altKey: true }]) {
    const ev = press('j', mod);
    assert.strictEqual(ev.defaultPrevented, false);
    assert.strictEqual(doc.activeElement, b1);
  }

  // Escape is a no-op when detail-region is empty.
  assert.strictEqual(press('Escape').defaultPrevented, false);

  // Escape clears non-empty detail-region, unhides results-region, removes inert, and focuses origin row.
  detail.innerHTML = '<section class="detail">Event details</section>';
  detail.attrs['data-origin'] = '2';
  region.hidden = true;
  region.setAttribute('inert', '');
  doc.activeElement = env.elements['detail-heading'];

  // While results-region is hidden, j/k do not move focus into hidden results.
  assert.strictEqual(press('j').defaultPrevented, false);
  assert.strictEqual(doc.activeElement, env.elements['detail-heading']);

  const esc = press('Escape');
  assert.strictEqual(esc.defaultPrevented, true);
  assert.strictEqual(detail.innerHTML, '');
  assert.strictEqual(region.hidden, false);
  assert.strictEqual(region.attrs.inert, undefined);
  assert.strictEqual(doc.activeElement, b2);

  // Escape without data-origin falls back to active/first row button.
  detail.innerHTML = '<section class="detail">Live detail</section>';
  delete detail.attrs['data-origin'];
  region.hidden = true;
  doc.activeElement = env.elements['detail-heading'];
  assert.strictEqual(press('Escape').defaultPrevented, true);
  assert.strictEqual(detail.innerHTML, '');
  assert.strictEqual(region.hidden, false);
  assert.strictEqual(doc.activeElement, b2);
});

test('surrounding swap keeps detail open, copy CLI uses clipboard, and export form does not disable button', async () => {
  const env = makeEnv();
  const docListeners = {};
  const statusEl = env.elements['status'];
  statusEl.focusCount = 0;
  statusEl.focus = () => { statusEl.focusCount++; };
  const detailRegion = env.elements['detail-region'];
  detailRegion.innerHTML = '<section class="detail">Event details</section>';
  const resultsRegion = env.elements['results-region'];
  resultsRegion.hidden = true;
  let surroundingFocused = 0;
  env.elements['surrounding-heading'] = { focus: () => { surroundingFocused++; } };

  env.sandbox.document.addEventListener = (type, cb) => {
    (docListeners[type] = docListeners[type] || []).push(cb);
  };
  let copiedText = '';
  env.sandbox.navigator = {
    clipboard: {
      writeText: (text) => {
        copiedText = text;
        return Promise.resolve();
      }
    }
  };
  env.sandbox.setTimeout = (fn) => { fn(); return 1; };

  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);

  // 1. /investigate/context sets kind=surrounding, allows swap, and preserves #detail-region.
  const xhr = {
    status: 200,
    responseURL: 'http://localhost:8080/investigate/context',
    getResponseHeader: (name) => ({
      'Content-Type': 'text/html; charset=utf-8',
      'X-Fragment-Kind': 'surrounding',
      'X-Generation': '2',
      'X-Sequence': '2',
      'X-Selection': '42',
      'X-Origin': '42'
    }[name] || '')
  };
  const cfgEv = { detail: { path: '/investigate/context', parameters: { id: '42' } }, preventDefault: () => { throw new Error('unexpected preventDefault'); } };
  env.listeners['htmx:configRequest'](cfgEv);
  env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { path: '/investigate/context', parameters: { id: '42' } } } });
  let swapPrevented = false;
  env.listeners['htmx:beforeSwap']({ detail: { xhr }, preventDefault: () => { swapPrevented = true; } });
  assert.strictEqual(swapPrevented, false);
  env.listeners['htmx:afterSwap']({ detail: { xhr } });
  assert.strictEqual(detailRegion.innerHTML, '<section class="detail">Event details</section>');
  assert.strictEqual(resultsRegion.hidden, true);
  assert.strictEqual(surroundingFocused, 1);

  // 2. Clicking btn-copy-cli copies data-cli-cmd and announces status.
  const cliBtn = {
    id: 'btn-copy-cli',
    getAttribute: (k) => (k === 'data-cli-cmd' ? "ledge query --url 'https://<PUBLIC_HOST>' --token-file /path/to/read.token" : null)
  };
  for (const cb of docListeners.click || []) cb({ target: cliBtn });
  await Promise.resolve();
  assert.strictEqual(copiedText, "ledge query --url 'https://<PUBLIC_HOST>' --token-file /path/to/read.token");
  assert.strictEqual(statusEl.textContent, 'CLI command copied');

  // 3. Submitting a form with data-no-disable="true" keeps its button enabled.
  const exportBtn = { tagName: 'BUTTON', isConnected: true, disabled: false, setAttribute: () => {} };
  const exportForm = { getAttribute: (k) => (k === 'data-no-disable' ? 'true' : null) };
  for (const cb of docListeners.submit || []) cb({ target: exportForm, submitter: exportBtn });
  assert.strictEqual(exportBtn.disabled, false);
});

test('histogram SVG bar click and keyboard activation trigger bucket zoom form', () => {
  const env = makeEnv();
  const docListeners = {};
  const doc = env.sandbox.document;
  doc.addEventListener = (type, cb) => {
    (docListeners[type] = docListeners[type] || []).push(cb);
  };
  let bucketClicks = 0;
  env.elements['hist-bucket-18'] = {
    id: 'hist-bucket-18',
    click() { bucketClicks++; }
  };
  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);

  const barGroup = {
    tagName: 'g',
    parentNode: doc,
    getAttribute: (k) => (k === 'data-bucket-index' ? '18' : null)
  };
  const barRect = {
    tagName: 'rect',
    parentNode: barGroup,
    getAttribute: () => null
  };

  // Clicking a colored <rect> inside <g class="hist-bar"> triggers #hist-bucket-18.click().
  let clickPrevented = false;
  for (const cb of docListeners.click || []) {
    cb({ target: barRect, preventDefault() { clickPrevented = true; } });
  }
  assert.strictEqual(bucketClicks, 1);
  assert.strictEqual(clickPrevented, true);

  // Pressing Enter and Space on focused <g class="hist-bar"> also triggers #hist-bucket-18.click().
  for (const key of ['Enter', ' ']) {
    let keyPrevented = false;
    for (const cb of docListeners.keydown || []) {
      cb({
        key,
        target: barGroup,
        ctrlKey: false,
        metaKey: false,
        altKey: false,
        preventDefault() { keyPrevented = true; }
      });
    }
    assert.strictEqual(keyPrevented, true);
  }
  assert.strictEqual(bucketClicks, 3);
});

test('left sidebar filter changes auto-search, preserve focus, validate partial inputs, and ignore view-name', () => {
  const env = makeEnv();
  const docListeners = {};
  const doc = env.sandbox.document;
  doc.activeElement = null;
  doc.addEventListener = (type, cb) => {
    (docListeners[type] = docListeners[type] || []).push(cb);
  };

  let nextTimerId = 1;
  const timers = new Map();
  env.sandbox.setTimeout = (fn, ms) => {
    const id = nextTimerId++;
    timers.set(id, { fn, ms });
    return id;
  };
  env.sandbox.clearTimeout = (id) => {
    timers.delete(id);
  };

  const filters = {
    id: 'filters',
    tagName: 'FORM',
    parentNode: doc
  };
  const timeSelect = { id: 'time-select', tagName: 'SELECT', name: 'preset', value: '15m', parentNode: filters };
  const fromInput = { id: 'f-from', tagName: 'INPUT', name: 'from', value: '2026-06-15T11:45:00Z', parentNode: filters };
  const toInput = { id: 'f-to', tagName: 'INPUT', name: 'to', value: '2026-06-15T12:00:00Z', parentNode: filters };
  const sevSelect = { id: 'severity-select', tagName: 'SELECT', name: 'severity', value: '1', parentNode: filters };
  const traceInput = { id: 'f-trace-id', tagName: 'INPUT', name: 'trace_id', value: '', parentNode: filters };
  const term1 = { id: 'msg-term-1', tagName: 'INPUT', name: 'term', value: '', parentNode: filters };
  const viewName = { id: 'view-name', tagName: 'INPUT', name: 'view', value: '', parentNode: filters };
  const predCard = {
    tagName: 'DIV',
    className: 'pair pred-card',
    parentNode: filters,
    querySelector: (sel) => (sel === 'input[name="path"]' ? predPath : null)
  };
  const predPath = { id: 'pred-1', tagName: 'INPUT', name: 'path', value: '', parentNode: predCard };
  const predOp = { tagName: 'SELECT', name: 'op', value: 'eq', parentNode: predCard };
  const predType = { tagName: 'SELECT', name: 'ptype', value: 'string', parentNode: predCard };
  const predVal = { tagName: 'INPUT', name: 'pval', value: '', parentNode: predCard };

  const hiddenExactSev = { tagName: 'INPUT', type: 'hidden', name: 'exact_severity', value: '17', removed: false, remove() { this.removed = true; } };
  filters.querySelectorAll = (sel) => {
    if (sel === 'input[name=exact_severity]') return hiddenExactSev.removed ? [] : [hiddenExactSev];
    if (sel === 'input[name="term"]') return [term1];
    if (sel === 'input[name="path"]') return [predPath];
    if (sel === 'select[name="op"]') return [predOp];
    if (sel === 'select[name="ptype"]') return [predType];
    if (sel === 'input[name="pval"]') return [predVal];
    return [];
  };

  let resultsHeadingFocuses = 0;
  env.elements['results-heading'].focus = () => { resultsHeadingFocuses++; };
  env.elements['filters'] = filters;
  env.elements['time-select'] = timeSelect;
  env.elements['f-from'] = fromInput;
  env.elements['f-to'] = toInput;
  env.elements['severity-select'] = sevSelect;
  env.elements['f-trace-id'] = traceInput;
  env.elements['msg-term-1'] = term1;
  env.elements['pred-1'] = predPath;
  env.elements['view-name'] = viewName;

  const submittedIntents = [];
  env.elements['btn-search-implicit'] = {
    id: 'btn-search-implicit',
    tagName: 'BUTTON',
    disabled: false,
    click() {
      const params = { intent: 'search' };
      env.listeners['htmx:configRequest']({ detail: { path: '/investigate/search', parameters: params }, preventDefault() {} });
      submittedIntents.push(params.intent);
      const xhr = {
        status: 200,
        responseURL: 'http://localhost:8080/investigate/search',
        getResponseHeader(h) {
          if (h === 'Content-Type') return 'text/html';
          if (h === 'X-Fragment-Kind') return 'results';
          if (h === 'X-Generation') return params.generation;
          if (h === 'X-Sequence') return params.sequence;
          return '';
        }
      };
      env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { path: '/investigate/search', parameters: params } } });
      env.listeners['htmx:afterSwap']({ detail: { xhr } });
    }
  };

  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);

  function dispatch(type, target) {
    for (const cb of docListeners[type] || []) cb({ target });
  }
  function flushTimers() {
    for (const [id, item] of [...timers.entries()]) {
      timers.delete(id);
      item.fn();
    }
  }

  // 1. Changing severity <select> clears any hidden exact_severity, immediately triggers auto_search, and preserves focus.
  doc.activeElement = sevSelect;
  sevSelect.value = '17';
  dispatch('change', sevSelect);
  assert.strictEqual(hiddenExactSev.removed, true);
  assert.strictEqual(hiddenExactSev.value, '');
  assert.deepStrictEqual(submittedIntents, ['auto_search']);
  assert.strictEqual(resultsHeadingFocuses, 0);

  // 2. Typing in #msg-term-1 debounces, then triggers auto_search without stealing focus.
  doc.activeElement = term1;
  term1.value = 'check';
  dispatch('input', term1);
  assert.strictEqual(submittedIntents.length, 1);
  assert.strictEqual(timers.size, 1);
  term1.value = 'checkout';
  dispatch('input', term1);
  assert.strictEqual(timers.size, 1);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 2);
  assert.strictEqual(submittedIntents[1], 'auto_search');
  assert.strictEqual(resultsHeadingFocuses, 0);

  // Blur (change) after search already ran for the same filter snapshot does NOT duplicate search.
  dispatch('change', term1);
  assert.strictEqual(submittedIntents.length, 2);

  // 3. Typing in #view-name never triggers auto_search.
  viewName.value = 'saved_ops';
  dispatch('input', viewName);
  dispatch('change', viewName);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 2);

  // 4. Partial trace_id is skipped; valid 32-hex trace_id triggers auto_search.
  doc.activeElement = traceInput;
  traceInput.value = '4bf92f35';
  dispatch('input', traceInput);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 2);
  traceInput.value = '4bf92f3577b34da6a3ce929d0e0e4736';
  dispatch('input', traceInput);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 3);

  // OOB swap of focused #f-trace-id is suppressed so typing isn't interrupted; unfocused swaps normally.
  const oobFocused = { detail: { target: traceInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobFocused);
  assert.strictEqual(oobFocused.detail.shouldSwap, false);
  const oobUnfocused = { detail: { target: fromInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobUnfocused);
  assert.strictEqual(oobUnfocused.detail.shouldSwap, true);

  // OOB swap of #f-query-bar and paired #f-q-hash is suppressed while #f-query-bar is focused,
  // and allowed when focus is elsewhere (e.g. after sidebar edits).
  const qbInput = { id: 'f-query-bar', name: 'q', value: 'level:ERROR' };
  const qHashInput = { id: 'f-q-hash', name: 'q_hash', value: '0123456789abcdef' };
  env.elements['f-query-bar'] = qbInput;
  env.elements['f-q-hash'] = qHashInput;
  doc.activeElement = qbInput;
  const oobQbFocused = { detail: { target: qbInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobQbFocused);
  assert.strictEqual(oobQbFocused.detail.shouldSwap, false);
  const oobHashWhileQbFocused = { detail: { target: qHashInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobHashWhileQbFocused);
  assert.strictEqual(oobHashWhileQbFocused.detail.shouldSwap, false);
  doc.activeElement = traceInput;
  const oobQbUnfocused = { detail: { target: qbInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobQbUnfocused);
  assert.strictEqual(oobQbUnfocused.detail.shouldSwap, true);
  const oobHashUnfocused = { detail: { target: qHashInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobHashUnfocused);
  assert.strictEqual(oobHashUnfocused.detail.shouldSwap, true);

  // 5. Editing #f-from switches #time-select to custom and validates RFC3339 timestamps.
  fromInput.value = 'not-a-time';
  dispatch('input', fromInput);
  assert.strictEqual(timeSelect.value, 'custom');
  flushTimers();
  assert.strictEqual(submittedIntents.length, 3);
  fromInput.value = '2026-06-15T11:50:00Z';
  dispatch('input', fromInput);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 4);

  // 6. Predicate op/ptype/pval changes on an empty path do not trigger search; complete predicates do.
  predOp.value = 'exists';
  dispatch('change', predOp);
  assert.strictEqual(submittedIntents.length, 4);
  predPath.value = 'task.';
  dispatch('input', predPath);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 4);
  predPath.value = 'task.attempt';
  dispatch('input', predPath);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 5);
  predOp.value = 'eq';
  predType.value = 'integer';
  predVal.value = '';
  dispatch('change', predType);
  assert.strictEqual(submittedIntents.length, 5);
  predVal.value = '1';
  dispatch('input', predVal);
  flushTimers();
  assert.strictEqual(submittedIntents.length, 6);

  // 7. Removing a non-empty term schedules auto_search after settle.
  const rmXhr = {
    status: 200,
    responseURL: 'http://localhost:8080/investigate/search',
    getResponseHeader(h) {
      if (h === 'Content-Type') return 'text/html';
      if (h === 'X-Fragment-Kind') return 'filters-form';
      return '';
    }
  };
  env.listeners['htmx:configRequest']({ detail: { path: '/investigate/search', parameters: { intent: 'remove_term:0' } }, preventDefault() {} });
  env.listeners['htmx:beforeRequest']({ detail: { xhr: rmXhr, requestConfig: { path: '/investigate/search', parameters: { intent: 'remove_term:0' } } } });
  term1.value = '';
  env.listeners['htmx:afterSwap']({ detail: { xhr: rmXhr } });
  assert.strictEqual(submittedIntents.length, 6);
  env.listeners['htmx:afterSettle']({});
  assert.strictEqual(submittedIntents.length, 7);
});

test('passkey.js redirects to /login on 401 redirect and ignores foreign URLs', async () => {
  const passkeySrc = fs.readFileSync('internal/server/web/passkey.js', 'utf8');
  async function runCase(status, payload) {
    const replaced = [];
    const msgEl = { textContent: '' };
    let onClick = null;
    const btn = {
      disabled: true,
      getAttribute: (k) => (k === 'data-csrf' ? 'csrf123' : ''),
      addEventListener: (ev, cb) => { if (ev === 'click') onClick = cb; }
    };
    const sandbox = {
      window: {
        PublicKeyCredential: function () {},
        location: { replace(u) { replaced.push(u); } }
      },
      navigator: { credentials: { create: async () => { throw new Error('unexpected'); } } },
      document: {
        querySelector: (sel) => (sel === '[data-passkey-msg]' ? msgEl : sel === '[data-passkey-name]' ? { value: 'Key' } : null),
        querySelectorAll: (sel) => (sel === '[data-passkey-register]' ? [btn] : [])
      },
      URLSearchParams,
      Promise,
      Error,
      fetch: async () => ({
        ok: status >= 200 && status < 300,
        status,
        json: async () => payload
      })
    };
    vm.runInNewContext(passkeySrc, sandbox);
    assert.strictEqual(btn.disabled, false);
    onClick();
    await new Promise((r) => setTimeout(r, 10));
    return { replaced, msg: msgEl.textContent, disabled: btn.disabled };
  }

  const okRedir = await runCase(401, { error: 'Your session expired. Please sign in again.', redirect: '/login' });
  assert.deepStrictEqual(okRedir.replaced, ['/login']);
  assert.strictEqual(okRedir.msg, '');

  const badRedir = await runCase(401, { error: 'Auth failed', redirect: '//evil.example/phish' });
  assert.deepStrictEqual(badRedir.replaced, []);
  assert.strictEqual(badRedir.msg, 'Auth failed');
  assert.strictEqual(badRedir.disabled, false);
});

test('12h preset auto-searches and UTC calendar/time picker updates from/to cleanly', () => {
  const env = makeEnv();
  const docListeners = {};
  const doc = env.sandbox.document;
  doc.activeElement = null;
  doc.addEventListener = (type, cb) => {
    (docListeners[type] = docListeners[type] || []).push(cb);
  };

  function makeNode(tag, id, cls) {
    const node = {
      tagName: tag.toUpperCase(),
      id: id || '',
      className: cls || '',
      type: '',
      name: '',
      value: '',
      textContent: '',
      children: [],
      parentNode: null,
      attrs: {},
      focusCount: 0,
      setAttribute(k, v) { this.attrs[k] = String(v); },
      getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
      removeAttribute(k) { delete this.attrs[k]; },
      appendChild(child) {
        if (child.parentNode && child.parentNode.removeChild) child.parentNode.removeChild(child);
        child.parentNode = this;
        this.children.push(child);
        if (child.id) env.elements[child.id] = child;
        return child;
      },
      removeChild(child) {
        const i = this.children.indexOf(child);
        if (i >= 0) this.children.splice(i, 1);
        if (child.parentNode === this) child.parentNode = null;
        if (child.id && env.elements[child.id] === child) delete env.elements[child.id];
        return child;
      },
      remove() {
        if (this.parentNode) this.parentNode.removeChild(this);
      },
      focus() {
        this.focusCount++;
        doc.activeElement = this;
      }
    };
    Object.defineProperty(node, 'innerHTML', {
      get() { return ''; },
      set(v) {
        if (v === '') {
          for (const c of this.children) c.parentNode = null;
          this.children.length = 0;
        }
      }
    });
    if (node.id) env.elements[node.id] = node;
    return node;
  }

  function findAll(root, pred) {
    const out = [];
    for (const c of root.children || []) {
      if (pred(c)) out.push(c);
      out.push(...findAll(c, pred));
    }
    return out;
  }

  doc.createElement = (tag) => makeNode(tag, '', '');

  const filters = makeNode('form', 'filters', '');
  filters.parentNode = doc;
  filters.querySelectorAll = () => [];
  const timeSelect = makeNode('select', 'time-select', '');
  timeSelect.name = 'preset';
  timeSelect.value = '15m';
  filters.appendChild(timeSelect);

  const fromField = makeNode('div', '', 'time-field');
  const fromRow = makeNode('div', '', 'time-input-row');
  const fromInput = makeNode('input', 'f-from', 'mono-input');
  fromInput.name = 'from';
  fromInput.value = '2026-06-15T11:45:00Z';
  const pickFromBtn = makeNode('button', 'btn-pick-from', 'btn-secondary btn-compact time-pick-btn');
  pickFromBtn.setAttribute('data-time-picker', 'f-from');
  pickFromBtn.setAttribute('aria-expanded', 'false');
  const pickFromIcon = makeNode('svg', '', '');
  pickFromBtn.appendChild(pickFromIcon);
  fromRow.appendChild(fromInput);
  fromRow.appendChild(pickFromBtn);
  fromField.appendChild(fromRow);
  filters.appendChild(fromField);

  const toField = makeNode('div', '', 'time-field');
  const toRow = makeNode('div', '', 'time-input-row');
  const toInput = makeNode('input', 'f-to', 'mono-input');
  toInput.name = 'to';
  toInput.value = '2026-06-15T12:00:00Z';
  const pickToBtn = makeNode('button', 'btn-pick-to', 'btn-secondary btn-compact time-pick-btn');
  pickToBtn.setAttribute('data-time-picker', 'f-to');
  pickToBtn.setAttribute('aria-expanded', 'false');
  toRow.appendChild(toInput);
  toRow.appendChild(pickToBtn);
  toField.appendChild(toRow);
  filters.appendChild(toField);

  const submittedIntents = [];
  env.elements['btn-search-implicit'] = {
    id: 'btn-search-implicit',
    tagName: 'BUTTON',
    disabled: false,
    click() {
      const params = { intent: 'search' };
      env.listeners['htmx:configRequest']({ detail: { path: '/investigate/search', parameters: params }, preventDefault() {} });
      submittedIntents.push({ intent: params.intent, preset: timeSelect.value, from: fromInput.value, to: toInput.value });
      const xhr = {
        status: 200,
        responseURL: 'http://localhost:8080/investigate/search',
        getResponseHeader(h) {
          if (h === 'Content-Type') return 'text/html';
          if (h === 'X-Fragment-Kind') return 'results';
          if (h === 'X-Generation') return params.generation;
          if (h === 'X-Sequence') return params.sequence;
          return '';
        }
      };
      env.listeners['htmx:beforeRequest']({ detail: { xhr, requestConfig: { path: '/investigate/search', parameters: params } } });
      env.listeners['htmx:afterSwap']({ detail: { xhr } });
    }
  };

  vm.runInNewContext(fs.readFileSync(APP_PATH, 'utf8'), env.sandbox);

  function dispatch(type, target, extra) {
    const ev = Object.assign({
      target,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; }
    }, extra || {});
    for (const cb of docListeners[type] || []) cb(ev);
    return ev;
  }

  // 1. Selecting 12h preset triggers auto_search even if custom timestamps are blank.
  fromInput.value = '';
  toInput.value = '';
  timeSelect.value = '12h';
  dispatch('change', timeSelect);
  assert.strictEqual(submittedIntents.length, 1);
  assert.strictEqual(submittedIntents[0].preset, '12h');
  assert.strictEqual(submittedIntents[0].intent, 'auto_search');

  // Restore valid timestamps for picker tests.
  fromInput.value = '2026-06-15T11:45:00Z';
  toInput.value = '2026-06-15T12:00:00Z';

  // 2. Clicking the SVG child inside #btn-pick-from opens the popover with June 2026 and 11:45:00.
  dispatch('click', pickFromIcon);
  const pop = env.elements['time-picker-popover'];
  assert.ok(pop, 'picker popover mounted');
  assert.strictEqual(pop.parentNode, fromField);
  assert.strictEqual(pickFromBtn.getAttribute('aria-expanded'), 'true');
  const monthLabel = findAll(pop, (n) => n.className === 'tp-month-label')[0];
  assert.strictEqual(monthLabel.textContent, 'June 2026');
  const unitInputs = findAll(pop, (n) => n.getAttribute('data-tp-unit') !== null);
  assert.strictEqual(unitInputs.length, 3);
  for (const inp of unitInputs) {
    assert.strictEqual(inp.name, '', 'popover inputs must not carry a form field name');
  }
  const [hourInp, minInp, secInp] = unitInputs;
  assert.strictEqual(hourInp.value, '11');
  assert.strictEqual(minInp.value, '45');
  assert.strictEqual(secInp.value, '00');

  // 3. OOB swap on BOTH #f-from and #f-to is blocked while either picker is open.
  const oobFromEv = { detail: { target: fromInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobFromEv);
  assert.strictEqual(oobFromEv.detail.shouldSwap, false);
  const oobToEv = { detail: { target: toInput, shouldSwap: true } };
  env.listeners['htmx:oobBeforeSwap'](oobToEv);
  assert.strictEqual(oobToEv.detail.shouldSwap, false);

  // 4. Previous/Next month navigation updates month label (with aria-live="polite") cleanly.
  assert.strictEqual(monthLabel.getAttribute('aria-live'), 'polite');
  const prevBtn = findAll(pop, (n) => n.getAttribute('data-tp-action') === 'prev')[0];
  const nextBtn = findAll(pop, (n) => n.getAttribute('data-tp-action') === 'next')[0];
  dispatch('click', prevBtn);
  assert.strictEqual(monthLabel.textContent, 'May 2026');
  dispatch('click', nextBtn);
  assert.strictEqual(monthLabel.textContent, 'June 2026');

  // 5. Clicking focused day 14 keeps keyboard focus on the new selected day button, updates #f-from live, and does not prematurely search.
  const day14 = findAll(pop, (n) => n.getAttribute('data-tp-day') === '14')[0];
  assert.ok(day14);
  doc.activeElement = day14;
  dispatch('click', day14);
  assert.strictEqual(fromInput.value, '2026-06-14T11:45:00Z');
  assert.strictEqual(timeSelect.value, 'custom');
  assert.strictEqual(submittedIntents.length, 1);
  assert.strictEqual(doc.activeElement.getAttribute('data-tp-day'), '14');
  assert.strictEqual(doc.activeElement.getAttribute('aria-pressed'), 'true');

  hourInp.value = '9';
  dispatch('change', hourInp);
  assert.strictEqual(hourInp.value, '09');
  minInp.value = '30';
  dispatch('change', minInp);
  secInp.value = '15';
  dispatch('change', secInp);
  assert.strictEqual(fromInput.value, '2026-06-14T09:30:15Z');
  assert.strictEqual(submittedIntents.length, 1);

  // 6. Clicking Apply closes popover, restores focus, and runs auto_search.
  const applyBtn = findAll(pop, (n) => n.getAttribute('data-tp-action') === 'apply')[0];
  dispatch('click', applyBtn);
  assert.strictEqual(env.elements['time-picker-popover'], undefined);
  assert.strictEqual(pickFromBtn.getAttribute('aria-expanded'), 'false');
  assert.strictEqual(pickFromBtn.focusCount, 1);
  assert.strictEqual(submittedIntents.length, 2);
  assert.strictEqual(submittedIntents[1].from, '2026-06-14T09:30:15Z');

  // 7. Switching directly from From picker to To picker preserves dirty changes and searches once closed.
  dispatch('click', pickFromBtn);
  const pop2 = env.elements['time-picker-popover'];
  const day15 = findAll(pop2, (n) => n.getAttribute('data-tp-day') === '15')[0];
  dispatch('click', day15);
  assert.strictEqual(fromInput.value, '2026-06-15T09:30:15Z');
  dispatch('click', pickToBtn);
  assert.strictEqual(submittedIntents.length, 2, 'switching directly to To picker does not fire premature search');
  const popTo = env.elements['time-picker-popover'];
  assert.strictEqual(popTo.parentNode, toField);
  assert.strictEqual(pickToBtn.getAttribute('aria-expanded'), 'true');
  assert.strictEqual(pickFromBtn.getAttribute('aria-expanded'), 'false');
  const toHourInp = findAll(popTo, (n) => n.getAttribute('data-tp-unit') === 'hour')[0];
  toHourInp.value = '13';
  const enterEv = dispatch('keydown', toHourInp, { key: 'Enter', ctrlKey: false, metaKey: false, altKey: false });
  assert.strictEqual(enterEv.defaultPrevented, true);
  assert.strictEqual(toInput.value, '2026-06-15T13:00:00Z');
  assert.strictEqual(env.elements['time-picker-popover'], undefined);
  assert.strictEqual(submittedIntents.length, 3);
  assert.strictEqual(submittedIntents[2].to, '2026-06-15T13:00:00Z');

  // 8. Outside click on an interactive control (button, select, histogram bar) closes without firing a racing auto_search.
  dispatch('click', pickFromBtn);
  const popInteractive = env.elements['time-picker-popover'];
  const day13 = findAll(popInteractive, (n) => n.getAttribute('data-tp-day') === '13')[0];
  dispatch('click', day13);
  assert.strictEqual(fromInput.value, '2026-06-13T09:30:15Z');
  const otherBtn = makeNode('button', 'btn-add-term', '');
  otherBtn.parentNode = filters;
  dispatch('click', otherBtn);
  assert.strictEqual(env.elements['time-picker-popover'], undefined);
  assert.strictEqual(submittedIntents.length, 3, 'outside click on button must not race auto_search');

  // 9. Forced close on detached popover clears carried dirty state so later reopen/close does not spuriously search.
  dispatch('click', pickFromBtn);
  const popDetach1 = env.elements['time-picker-popover'];
  const day12 = findAll(popDetach1, (n) => n.getAttribute('data-tp-day') === '12')[0];
  dispatch('click', day12);
  dispatch('click', pickToBtn);
  const popDetach2 = env.elements['time-picker-popover'];
  popDetach2.isConnected = false;
  env.listeners['htmx:afterSwap']({ detail: { xhr: { getResponseHeader: () => 'filters-form' } } });
  assert.strictEqual(env.elements['time-picker-popover'], undefined);
  dispatch('click', pickToBtn);
  const blankOutside = makeNode('div', '', '');
  blankOutside.parentNode = doc;
  dispatch('click', blankOutside);
  assert.strictEqual(submittedIntents.length, 3, 'carried dirty state cleared on forced close');

  // 10. Now (UTC) sets a valid UTC timestamp and Escape closes without triggering search.
  dispatch('click', pickToBtn);
  const pop3 = env.elements['time-picker-popover'];
  const nowBtn = findAll(pop3, (n) => n.getAttribute('data-tp-action') === 'now')[0];
  dispatch('click', nowBtn);
  assert.match(toInput.value, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/);
  const escEv = dispatch('keydown', nowBtn, { key: 'Escape', ctrlKey: false, metaKey: false, altKey: false });
  assert.strictEqual(escEv.defaultPrevented, true);
  assert.strictEqual(env.elements['time-picker-popover'], undefined);
  assert.strictEqual(submittedIntents.length, 3);
});

test('theme.js defaults to dark, toggles light/dark, persists, syncs tabs, and fails safely', () => {
  const THEME_PATH = 'internal/server/web/theme.js';
  const src = fs.readFileSync(THEME_PATH, 'utf8');

  function makeThemeEnv(opts) {
    const store = Object.create(null);
    if (opts && opts.initial !== undefined) store.ledge_theme = opts.initial;
    const rootAttrs = Object.create(null);
    const btnAttrs = Object.create(null);
    const btn = {
      parentNode: null,
      getAttribute(k) { return Object.prototype.hasOwnProperty.call(btnAttrs, k) ? btnAttrs[k] : null; },
      setAttribute(k, v) { btnAttrs[k] = String(v); }
    };
    btnAttrs['data-theme-toggle'] = '';
    const childSvg = {
      parentNode: btn,
      getAttribute() { return null; }
    };
    const docListeners = {};
    const winListeners = {};
    const doc = {
      readyState: (opts && opts.readyState) || 'loading',
      documentElement: {
        setAttribute(k, v) { rootAttrs[k] = String(v); },
        getAttribute(k) { return rootAttrs[k] || null; }
      },
      querySelectorAll(sel) {
        if (sel === '[data-theme-toggle]') return opts && opts.hideBtnBeforeReady && doc.readyState === 'loading' ? [] : [btn];
        return [];
      },
      addEventListener(ev, cb) { (docListeners[ev] = docListeners[ev] || []).push(cb); }
    };
    const localStorage = opts && opts.throwStorage ? {
      getItem() { throw new Error('blocked'); },
      setItem() { throw new Error('blocked'); }
    } : {
      getItem(k) { return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; },
      setItem(k, v) { store[k] = String(v); }
    };
    const win = {
      localStorage,
      addEventListener(ev, cb) { (winListeners[ev] = winListeners[ev] || []).push(cb); }
    };
    const sandbox = { document: doc, window: win };
    vm.runInNewContext(src, sandbox);
    return { store, rootAttrs, btnAttrs, btn, childSvg, doc, docListeners, winListeners };
  }

  // 1. Empty storage defaults to dark; clicking child SVG switches to light and persists.
  const e1 = makeThemeEnv({ readyState: 'complete' });
  assert.strictEqual(e1.rootAttrs['data-theme'], 'dark');
  assert.strictEqual(e1.btnAttrs['aria-pressed'], 'false');
  assert.strictEqual(e1.btnAttrs.title, 'Switch to light theme');
  e1.docListeners.click[0]({ target: e1.childSvg });
  assert.strictEqual(e1.rootAttrs['data-theme'], 'light');
  assert.strictEqual(e1.btnAttrs['aria-pressed'], 'true');
  assert.strictEqual(e1.btnAttrs.title, 'Switch to dark theme');
  assert.strictEqual(e1.store.ledge_theme, 'light');
  // Toggle back to dark.
  e1.docListeners.click[0]({ target: e1.btn });
  assert.strictEqual(e1.rootAttrs['data-theme'], 'dark');
  assert.strictEqual(e1.btnAttrs['aria-pressed'], 'false');
  assert.strictEqual(e1.store.ledge_theme, 'dark');

  // 2. Stored light applies immediately in <head> before DOMContentLoaded, then syncs buttons when ready.
  const e2 = makeThemeEnv({ initial: 'light', readyState: 'loading', hideBtnBeforeReady: true });
  assert.strictEqual(e2.rootAttrs['data-theme'], 'light');
  assert.strictEqual(e2.btnAttrs['aria-pressed'], undefined);
  e2.doc.readyState = 'interactive';
  e2.docListeners.DOMContentLoaded[0]();
  assert.strictEqual(e2.btnAttrs['aria-pressed'], 'true');
  assert.strictEqual(e2.btnAttrs.title, 'Switch to dark theme');

  // 3. Untrusted storage values normalize to dark.
  const e3 = makeThemeEnv({ initial: '"><script>alert(1)</script>', readyState: 'complete' });
  assert.strictEqual(e3.rootAttrs['data-theme'], 'dark');

  // 4. Cross-tab storage sync updates theme and ignores unrelated keys.
  e1.winListeners.storage[0]({ key: 'other_key', newValue: 'light' });
  assert.strictEqual(e1.rootAttrs['data-theme'], 'dark');
  e1.winListeners.storage[0]({ key: 'ledge_theme', newValue: 'light' });
  assert.strictEqual(e1.rootAttrs['data-theme'], 'light');
  assert.strictEqual(e1.btnAttrs['aria-pressed'], 'true');

  // 5. Blocked localStorage fails safely and still toggles in-memory.
  const e4 = makeThemeEnv({ throwStorage: true, readyState: 'complete' });
  assert.strictEqual(e4.rootAttrs['data-theme'], 'dark');
  e4.docListeners.click[0]({ target: e4.btn });
  assert.strictEqual(e4.rootAttrs['data-theme'], 'light');
});

test('theme.js supports system preference, live OS changes, custom IDE themes, and storage clear', () => {
  const THEME_PATH = 'internal/server/web/theme.js';
  const src = fs.readFileSync(THEME_PATH, 'utf8');

  function makeRichThemeEnv(opts) {
    const store = Object.create(null);
    if (opts && opts.initial !== undefined) store.ledge_theme = opts.initial;
    const rootAttrs = Object.create(null);
    const makeBtn = (attrs) => {
      const a = Object.assign(Object.create(null), attrs);
      const classes = new Set();
      return {
        parentNode: null,
        attrs: a,
        classes,
        classList: {
          toggle(name, on) { if (on) classes.add(name); else classes.delete(name); }
        },
        getAttribute(k) { return Object.prototype.hasOwnProperty.call(a, k) ? a[k] : null; },
        setAttribute(k, v) { a[k] = String(v); }
      };
    };
    const toggleBtn = makeBtn({ 'data-theme-toggle': '' });
    const selectBtns = ['dark', 'light', 'system', 'claude', 'tokyo-night', 'solarized-light'].map((id) =>
      makeBtn({ 'data-theme-select': id })
    );
    const byId = Object.fromEntries(selectBtns.map((b) => [b.attrs['data-theme-select'], b]));
    const activeLabel = { textContent: '' };
    const sysLabel = { textContent: '' };
    const docListeners = {};
    const winListeners = {};
    const mediaListeners = [];
    const media = {
      matches: !!(opts && opts.osLight),
      addEventListener(ev, cb) { if (ev === 'change') mediaListeners.push(cb); }
    };
    const doc = {
      readyState: 'complete',
      documentElement: {
        setAttribute(k, v) { rootAttrs[k] = String(v); },
        getAttribute(k) { return rootAttrs[k] || null; }
      },
      querySelectorAll(sel) {
        if (sel === '[data-theme-toggle]') return [toggleBtn];
        if (sel === '[data-theme-select]') return selectBtns;
        if (sel === '[data-theme-active-label]') return [activeLabel];
        if (sel === '[data-theme-system-label]') return [sysLabel];
        return [];
      },
      addEventListener(ev, cb) { (docListeners[ev] = docListeners[ev] || []).push(cb); }
    };
    const localStorage = {
      getItem(k) { return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; },
      setItem(k, v) { store[k] = String(v); },
      clear() { for (const k of Object.keys(store)) delete store[k]; }
    };
    const win = {
      localStorage,
      matchMedia(q) { return q === '(prefers-color-scheme: light)' ? media : { matches: false }; },
      addEventListener(ev, cb) { (winListeners[ev] = winListeners[ev] || []).push(cb); }
    };
    vm.runInNewContext(src, { document: doc, window: win });
    return { store, rootAttrs, toggleBtn, byId, activeLabel, sysLabel, media, mediaListeners, docListeners, winListeners };
  }

  // 1. System mode resolves OS light/dark and reacts live to matchMedia changes.
  const env = makeRichThemeEnv({ initial: 'system', osLight: true });
  assert.strictEqual(env.rootAttrs['data-theme'], 'light');
  assert.strictEqual(env.rootAttrs['data-color-scheme'], 'light');
  assert.strictEqual(env.rootAttrs['data-theme-pref'], 'system');
  assert.strictEqual(env.byId.system.attrs['aria-pressed'], 'true');
  assert.strictEqual(env.byId.system.classes.has('theme-option-active'), true);
  assert.strictEqual(env.activeLabel.textContent, 'System (Light)');
  assert.strictEqual(env.sysLabel.textContent, 'OS: Light');

  env.media.matches = false;
  env.mediaListeners[0]();
  assert.strictEqual(env.rootAttrs['data-theme'], 'dark');
  assert.strictEqual(env.rootAttrs['data-color-scheme'], 'dark');
  assert.strictEqual(env.rootAttrs['data-theme-pref'], 'system');
  assert.strictEqual(env.activeLabel.textContent, 'System (Dark)');
  assert.strictEqual(env.sysLabel.textContent, 'OS: Dark');

  // 2. Selecting a custom dark IDE theme (tokyo-night) applies and persists.
  const childSpan = { parentNode: env.byId['tokyo-night'], getAttribute() { return null; } };
  env.docListeners.click[0]({ target: childSpan });
  assert.strictEqual(env.rootAttrs['data-theme'], 'tokyo-night');
  assert.strictEqual(env.rootAttrs['data-color-scheme'], 'dark');
  assert.strictEqual(env.rootAttrs['data-theme-pref'], 'tokyo-night');
  assert.strictEqual(env.store.ledge_theme, 'tokyo-night');
  assert.strictEqual(env.byId['tokyo-night'].attrs['aria-pressed'], 'true');
  assert.strictEqual(env.byId.system.attrs['aria-pressed'], 'false');
  assert.strictEqual(env.activeLabel.textContent, 'Tokyo Night');

  // 3. Selecting a custom light IDE theme (solarized-light) sets light color-scheme and topbar toggle flips to dark.
  env.docListeners.click[0]({ target: env.byId['solarized-light'] });
  assert.strictEqual(env.rootAttrs['data-theme'], 'solarized-light');
  assert.strictEqual(env.rootAttrs['data-color-scheme'], 'light');
  assert.strictEqual(env.toggleBtn.attrs['aria-pressed'], 'true');
  assert.strictEqual(env.activeLabel.textContent, 'Solarized Light');
  env.docListeners.click[0]({ target: env.toggleBtn });
  assert.strictEqual(env.rootAttrs['data-theme'], 'dark');
  assert.strictEqual(env.rootAttrs['data-color-scheme'], 'dark');
  assert.strictEqual(env.store.ledge_theme, 'dark');

  // 4. Prototype keys normalize safely to dark; storage clear (key === null) resets to default dark.
  env.winListeners.storage[0]({ key: 'ledge_theme', newValue: 'constructor' });
  assert.strictEqual(env.rootAttrs['data-theme'], 'dark');
  env.docListeners.click[0]({ target: env.byId.claude });
  assert.strictEqual(env.rootAttrs['data-theme'], 'claude');
  env.store.ledge_theme = undefined;
  delete env.store.ledge_theme;
  env.winListeners.storage[0]({ key: null, newValue: null });
  assert.strictEqual(env.rootAttrs['data-theme'], 'dark');
  assert.strictEqual(env.rootAttrs['data-theme-pref'], 'dark');
});
