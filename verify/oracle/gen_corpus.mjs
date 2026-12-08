// Deterministic differential corpus generator. Emits JSONL lines with the
// WHATWG (Node URL) effective triple resolved against the site origin.
// Usage: node gen_corpus.mjs <out.jsonl> [count] [seed]
import fs from 'node:fs';

const outPath = process.argv[2] || '/tmp/oracle-corpus.jsonl';
const count = Number(process.argv[3] || 20000);
const seed = Number(process.argv[4] || 20261209);
const BASE = 'https://shop.example.test';

function mulberry32(a) {
  return function () {
    a |= 0; a = (a + 0x6D2B79F5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
const rnd = mulberry32(seed);
const pick = (arr) => arr[Math.floor(rnd() * arr.length)];

const explicit = [
  '', '   ', '\t\n\r', '/', '//', '?x=1', '#frag',
  'https://shop.example.test/', 'https://shop.example.test/pay?x=1',
  'https://SHOP.example.test/account?x=1', 'HTTPS://Shop.Example.Test/',
  'https://shop.example.test:443/pay', 'https://shop.example.test:0443/',
  'https://shop.example.test:80/', 'https://shop.example.test:8443/',
  'https://shop.example.test:65535/', 'https://shop.example.test:99999/',
  'http://shop.example.test/', 'http://shop.example.test:443/', 'HTTP://shop.example.test/',
  '//evil.example/x', '//evil.example:8443/x', '//shop.example.test.evil.com/',
  '////evil.example/', '//[::1]/',
  String.raw`/\evil.example/x`, String.raw`\/evil.example/x`, String.raw`\\evil.example\x`,
  String.raw`/\@evil.example/`,
  String.raw`https:\\evil.example\landing`, String.raw`https:/\evil.example\landing`,
  String.raw`https:\/\/evil.example\/landing`, String.raw`https:\\\\evil.example\\landing`,
  "http:\\\\evil.example\\", "https://evil.example\\",
  String.raw`https://evil.example\@shop.example.test/`,
  String.raw`https://shop.example.test\@evil.example/`,
  String.raw`https:\/\/shop.example.test\@evil`,
  "http:\\\\shop.example.test\\",
  'https://evil%2Eexample/', 'https://evil%2eexample./', 'https://shop%2Eexample.test/',
  'https://%73hop.example.test/', 'https://shop.example%2Etest/',
  'https://shop.example.test%2F..%2Fevil/', 'https://evil%252Eexample/',
  'https://shop.example.test%00.evil.example/', 'https://shop.example.test%40evil.example/',
  'https://shop.example.test@evil.example/', 'https://evil.example@shop.example.test/',
  'https://user:pass@shop.example.test/', 'https://shop.example.test%2f@evil.example/',
  'https://shop.example.test:443@evil.example/', 'https://@evil.example/',
  'https://evil.example/', 'https://evil.example.com/', 'https://shop.example.test.evil.com/',
  'https://evilshop.example.test/', 'https://shop-example.test/', 'https://127.0.0.1/',
  'https://169.254.169.254/latest/meta-data/', 'https://[::1]/', 'https://[2001:db8::1]:8443/',
  'ftp://shop.example.test/', 'ftp://evil.example/', 'javascript:alert(1)',
  'data:text/html,<script>alert(1)</script>', 'file:///etc/passwd', 'gopher://evil.example:70/',
  'https://[evil', 'https://shop.example.test:abc/', 'https://shop.example.test:-1/',
  '/account/next', 'account/final', '../x', '/\tstep', '  /account  ',
  'https://shop.example.test/a%20b', 'https://shop.example.test/a/b/../c',
  'https://shop.example.test/redirect?to=//evil.example',
  'https://shop.example.test/\\..\\..\\evil',
];

const tokens = ['', '/', '//', '\\\\', '\\', ':', '@', '%', '.', '-', '_',
  'a', 'b', 'e', 'v', 'i', 'l', 'x', '1', '2', '4', '3', '0', 'E', 'A', 's', 'h', 'o', 'p', 't', 'e', 's', 't', 'c', 'o', 'm',
  'example', 'shop', 'evil', 'test', 'com', 'org', '443', '80', '8443', '%2E', '%2e', '%2F', '%40', '%00',
  'https://', 'http://', 'https:\\\\', 'http:\\\\', '//', '/', '\\', '?', '#', '/x', '/path', '..', '@'];

function mutate(base) {
  let s = base;
  const ops = 1 + Math.floor(rnd() * 4);
  for (let k = 0; k < ops; k++) {
    const op = Math.floor(rnd() * 6);
    if (s.length > 1200) { s = s.slice(0, 1200); }
    switch (op) {
      case 0: { // insert token at random position
        const pos = Math.floor(rnd() * (s.length + 1));
        const tok = pick(tokens);
        s = s.slice(0, pos) + tok + s.slice(pos);
        break;
      }
      case 1: { // delete random char
        if (s.length > 0) {
          const pos = Math.floor(rnd() * s.length);
          s = s.slice(0, pos) + s.slice(pos + 1);
        }
        break;
      }
      case 2: { // replace random char
        if (s.length > 0) {
          const pos = Math.floor(rnd() * s.length);
          s = s.slice(0, pos) + pick(' /\\:@%.-_0123456789abcdefABCDEF') + s.slice(pos + 1);
        }
        break;
      }
      case 3: { // case flip
        if (s.length > 0) {
          const pos = Math.floor(rnd() * s.length);
          const c = s[pos];
          s = s.slice(0, pos) + (c === c.toUpperCase() ? c.toLowerCase() : c.toUpperCase()) + s.slice(pos + 1);
        }
        break;
      }
      case 4: { // prepend prefix
        s = pick(['//', '/\\', '\\/', '\\\\', '/', '\\', 'https://', 'https:\\\\', 'http://', '?', '#']) + s;
        break;
      }
      case 5: { // append suffix
        s = s + pick(['/x', '/landing', '?q=1', '#f', '@evil.example', ':443', ':8443', ':80', '%2Eexample', '\\', '/..', '//evil']);
        break;
      }
    }
  }
  if (s.length > 2048) s = s.slice(0, 2048);
  return s;
}

const lines = [];
const seen = new Set();
function emit(raw) {
  if (seen.has(raw)) return;
  seen.add(raw);
  let rec = { raw, nodeOk: false, scheme: '', host: '', port: '', username: '', password: '', error: '' };
  try {
    const u = new URL(raw, BASE);
    rec.nodeOk = true;
    rec.scheme = u.protocol;
    rec.host = u.hostname;
    rec.port = u.port;
    rec.username = u.username;
    rec.password = u.password;
  } catch (e) {
    rec.error = String(e.message || e);
  }
  lines.push(JSON.stringify(rec));
}
for (const p of explicit) emit(p);
let guard = 0;
while (lines.length < count && guard < count * 20) {
  guard++;
  const base = rnd() < 0.6 ? pick(explicit) : pick(tokens);
  emit(mutate(base));
}
fs.writeFileSync(outPath, lines.join('\n') + '\n');
console.log(`corpus written: ${lines.length} cases -> ${outPath} (guard=${guard})`);
