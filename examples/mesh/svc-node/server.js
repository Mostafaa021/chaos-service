// svc-node is the Node.js implementation of the demo mesh service contract
// (examples/mesh/CONTRACT.md, design §32). Only node:http and prom-client.
'use strict';

const http = require('node:http');
const client = require('prom-client');

// ---- configuration -------------------------------------------------------

const env = (k, d) => (process.env[k] ? process.env[k] : d);
const envNum = (k, d) => {
  const v = Number(process.env[k]);
  return process.env[k] && Number.isFinite(v) ? v : d;
};

// parseDuration accepts the Go-style values used in compose: "800ms", "1.2s", "2s".
function parseDuration(s, defMs) {
  const m = /^(\d+(?:\.\d+)?)(ms|s|m)$/.exec(String(s || '').trim());
  if (!m) return defMs;
  const n = Number(m[1]);
  return m[2] === 'ms' ? n : m[2] === 's' ? n * 1000 : n * 60000;
}

function parseDownstreams(s) {
  return String(s || '')
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean)
    .map((p) => {
      const critical = p.endsWith('!');
      const [name, hostport] = p.replace(/[!?]+$/, '').split('@');
      if (!hostport) throw new Error(`bad DOWNSTREAMS entry "${p}" (want name@host:port! or ?)`);
      const [host, port] = hostport.split(':');
      return { name, host, port: Number(port), critical };
    });
}

const cfg = {
  name: env('SERVICE_NAME', 'svc'),
  gateway: env('MODE', 'service') === 'gateway',
  port: envNum('PORT', 8080),
  prob: envNum('CALL_PROBABILITY', 0.7),
  maxHops: envNum('MAX_HOPS', 5),
  workMin: envNum('WORK_MIN_MS', 5),
  workMax: envNum('WORK_MAX_MS', 30),
  timeoutMs: parseDuration(process.env.UPSTREAM_TIMEOUT, 800),
  children: parseDownstreams(process.env.DOWNSTREAMS),
};

// ---- metrics (same names/labels as every other stack) --------------------

const registry = new client.Registry();
const requests = new client.Counter({
  name: 'demo_http_requests_total', help: 'Requests served.',
  labelNames: ['service', 'code'], registers: [registry],
});
const duration = new client.Histogram({
  name: 'demo_http_request_duration_seconds', help: 'Request latency.',
  labelNames: ['service'], buckets: [0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5],
  registers: [registry],
});
const calls = new client.Counter({
  name: 'demo_downstream_calls_total', help: 'Calls to downstreams by outcome.',
  labelNames: ['service', 'downstream', 'outcome'], registers: [registry],
});
const info = new client.Gauge({
  name: 'demo_service_info', help: 'Which stack implements this service (always 1).',
  labelNames: ['service', 'stack', 'runtime'], registers: [registry],
});
info.labels(cfg.name, 'node', process.version).set(1);

// ---- request handling ----------------------------------------------------

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const randInt = (n) => Math.floor(Math.random() * n);

function shuffle(a) {
  const out = a.slice();
  for (let i = out.length - 1; i > 0; i--) {
    const j = randInt(i + 1);
    [out[i], out[j]] = [out[j], out[i]];
  }
  return out;
}

function chooseDownstreams(hops) {
  if (hops >= cfg.maxHops || cfg.children.length === 0) return [];
  if (cfg.gateway) {
    const k = 1 + randInt(Math.min(3, cfg.children.length));
    return shuffle(cfg.children).slice(0, k);
  }
  return cfg.children.filter(() => Math.random() < cfg.prob);
}

// callDownstream resolves to "ok" | "error" | "timeout". agent:false means a
// fresh TCP connection per call (Connection: close), as the contract requires.
function callDownstream(d, hops) {
  return new Promise((resolve) => {
    let settled = false;
    let timer;
    // The timer is only cleared once an outcome is known, so it is a guaranteed
    // backstop: every call settles within timeoutMs, whatever the socket does.
    const done = (outcome) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(outcome);
    };
    const req = http.request(
      { host: d.host, port: d.port, path: '/work', method: 'GET', agent: false,
        headers: { 'X-Hops': String(hops) } },
      (res) => {
        res.resume(); // drain the body
        res.on('end', () => done(res.statusCode >= 500 ? 'error' : 'ok'));
        res.on('error', () => done('error'));
      },
    );
    timer = setTimeout(() => { done('timeout'); req.destroy(); }, cfg.timeoutMs);
    req.on('error', () => done('error'));
    req.end();
  });
}

async function work(req, res) {
  const start = process.hrtime.bigint();
  const hops = parseInt(req.headers['x-hops'], 10) || 0;
  let code = 200;
  try {
    await sleep(cfg.workMin + randInt(Math.max(1, cfg.workMax - cfg.workMin + 1)));

    const chosen = chooseDownstreams(hops);
    const outcomes = await Promise.all(chosen.map((d) => callDownstream(d, hops + 1)));

    let failedCritical = '';
    let degraded = false;
    outcomes.forEach((outcome, i) => {
      const d = chosen[i];
      if (outcome === 'ok') {
        calls.labels(cfg.name, d.name, 'ok').inc();
      } else if (d.critical) {
        calls.labels(cfg.name, d.name, outcome).inc();
        failedCritical = d.name;
      } else {
        calls.labels(cfg.name, d.name, 'fallback').inc();
        degraded = true;
      }
    });

    if (failedCritical) {
      code = 503;
      res.writeHead(code, { 'Content-Type': 'text/plain' });
      res.end(`${cfg.name}: critical dependency ${failedCritical} failed\n`);
      return;
    }
    const headers = { 'Content-Type': 'text/plain' };
    if (degraded) headers['X-Degraded'] = 'true';
    res.writeHead(code, headers);
    res.end(`${cfg.name} ok (hops=${hops}, called=${chosen.length}, degraded=${degraded}, stack=node)\n`);
  } finally {
    requests.labels(cfg.name, String(code)).inc();
    duration.labels(cfg.name).observe(Number(process.hrtime.bigint() - start) / 1e9);
  }
}

const server = http.createServer(async (req, res) => {
  const path = req.url.split('?')[0];
  try {
    if (path === '/work') return await work(req, res);
    if (path === '/healthz') { res.writeHead(200); return res.end('ok'); }
    if (path === '/metrics') {
      res.writeHead(200, { 'Content-Type': registry.contentType });
      return res.end(await registry.metrics());
    }
    res.writeHead(404); res.end('not found');
  } catch (err) {
    if (!res.headersSent) { res.writeHead(500); }
    res.end(String(err));
  }
});

server.keepAliveTimeout = 0; // every caller opens a new connection anyway
server.listen(cfg.port, () =>
  console.log(`${cfg.name} (node ${process.version}) listening on :${cfg.port}, downstreams=${cfg.children.length} gateway=${cfg.gateway}`));

// Node as PID 1 ignores SIGTERM unless handled: without this, `docker stop`
// waits for its kill timeout instead of stopping the container at once.
for (const sig of ['SIGTERM', 'SIGINT']) {
  process.on(sig, () => { server.close(); process.exit(0); });
}
