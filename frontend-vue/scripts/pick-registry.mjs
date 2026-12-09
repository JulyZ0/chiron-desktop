#!/usr/bin/env node

const DEFAULT_CANDIDATES = [
  'https://registry.npmjs.org',
  'https://registry.npmmirror.com',
];

const TIMEOUT_MS = Number(process.env.NPM_REGISTRY_PROBE_TIMEOUT_MS || 3000);

const extra = (process.env.NPM_REGISTRY_CANDIDATES || '')
  .split(',')
  .map((s) => s.trim())
  .filter(Boolean);

const candidates = [...new Set([...DEFAULT_CANDIDATES, ...extra])];

const normalize = (url) => url.replace(/\/+$/, '');

async function probe(base) {
  const started = Date.now();
  try {
    const res = await fetch(`${normalize(base)}/-/ping`, {
      signal: AbortSignal.timeout(TIMEOUT_MS),
      headers: { 'user-agent': 'chiron-registry-probe' },
    });
    if (!res.ok) {
      console.error(`[pick-registry] ${base} => HTTP ${res.status}`);
      return null;
    }
    return { url: normalize(base), ms: Date.now() - started };
  } catch (err) {
    const reason = err && err.name ? err.name : String(err);
    console.error(`[pick-registry] ${base} => ${reason}`);
    return null;
  }
}

const results = (await Promise.all(candidates.map(probe))).filter(Boolean);
if (results.length === 0) {
  console.error(`[pick-registry] no reachable registry among: ${candidates.join(', ')}`);
  process.exit(1);
}

results.sort((a, b) => a.ms - b.ms);
for (const r of results) {
  console.error(`[pick-registry] ${r.url} => ${r.ms}ms`);
}

process.stdout.write(results[0].url);
