'use strict';
/* PVM Desktop redesign prototype. Everything here is fake: no backend, no network,
   every command is shown but never run. Example data uses mock values only. */

/* ===== helpers ===== */
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
const ESC = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ESC[c]);
let LANG = 'zh';
const L = (zh, en) => (LANG === 'zh' ? zh : en);
const P = (p) => (Array.isArray(p) ? (LANG === 'zh' ? p[0] : p[1]) : (p ?? ''));
let SEQ = 0;
const nid = (p = 'x') => `${p}${++SEQ}`;
const reduced = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;
const qs = (s) => `"${s}"`;

/* ===== icons: one stroked path each on a 24 grid ===== */
const IC = {
  alert: 'M12 3a9 9 0 1 0 0 18a9 9 0 0 0 0-18z M12 8v4 M12 16h.01',
  arrowLeft: 'M19 12H5 M11 18l-6-6 6-6',
  arrowUp: 'M12 19V5 M6 11l6-6 6 6',
  arrowDown: 'M12 5v14 M18 13l-6 6-6-6',
  bolt: 'M13 2 4 14h7l-1 8 9-12h-7z',
  bell: 'M12 3v2 M6 17v-6a6 6 0 0 1 12 0v6 M4 17h16 M10 19a2 2 0 0 0 4 0',
  box: 'M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z M3.3 7 12 12l8.7-5 M12 22V12',
  camera: 'M4 8h3l2-3h6l2 3h3a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V9a1 1 0 0 1 1-1z M12 10a3.5 3.5 0 1 0 0 7a3.5 3.5 0 0 0 0-7z',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  chev: 'M9 6l6 6-6 6',
  chevronDown: 'M6 9l6 6 6-6',
  clock: 'M12 3a9 9 0 1 0 0 18a9 9 0 0 0 0-18z M12 7v5l3 2',
  cloud: 'M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9z',
  copy: 'M10 8h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10a2 2 0 0 1-2-2V10a2 2 0 0 1 2-2z M4 16a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2',
  cpu: 'M7 5h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2z M9.5 9.5h5v5h-5z M9 2v3 M15 2v3 M9 19v3 M15 19v3 M2 9h3 M2 15h3 M19 9h3 M19 15h3',
  cross: 'M6 6l12 12 M18 6L6 18',
  download: 'M12 3v12 M7 10l5 5 5-5 M5 21h14',
  drive: 'M3 13h18 M5.5 5h13l2.5 8v5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-5z M7 16h.01',
  edit: 'M4 20h4l10.5-10.5a2.1 2.1 0 0 0-3-3L5 17v3z M14 7l3 3',
  external: 'M14 4h6v6 M20 4l-9 9 M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5',
  files: 'M6 14l1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2',
  fingerprint: 'M5 15v-3a7 7 0 0 1 11.2-5.6 M18.6 9.5A7 7 0 0 1 19 12v2.5 M8 18.5V12a4 4 0 0 1 8 0v4.5c0 1.6-.3 3.1-.8 4.5 M12 11.5V15c0 2-.6 3.8-1.6 5.5',
  folder: 'M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.7-.9l-.8-1.2A2 2 0 0 0 7.9 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2z',
  gear: 'M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z M12 9a3 3 0 1 0 0 6a3 3 0 0 0 0-6z',
  globe: 'M12 3a9 9 0 1 0 0 18a9 9 0 0 0 0-18z M3 12h18 M12 3c2.5 2.6 3.8 5.6 3.8 9s-1.3 6.4-3.8 9c-2.5-2.6-3.8-5.6-3.8-9S9.5 5.6 12 3z',
  grid: 'M4 4h4v4H4z M10 4h4v4h-4z M16 4h4v4h-4z M4 10h4v4H4z M10 10h4v4h-4z M16 10h4v4h-4z M4 16h4v4H4z M10 16h4v4h-4z M16 16h4v4h-4z',
  grip: 'M9 5a1 1 0 1 0 0 2a1 1 0 0 0 0-2z M15 5a1 1 0 1 0 0 2a1 1 0 0 0 0-2z M9 11a1 1 0 1 0 0 2a1 1 0 0 0 0-2z M15 11a1 1 0 1 0 0 2a1 1 0 0 0 0-2z M9 17a1 1 0 1 0 0 2a1 1 0 0 0 0-2z M15 17a1 1 0 1 0 0 2a1 1 0 0 0 0-2z',
  info: 'M12 3a9 9 0 1 0 0 18a9 9 0 0 0 0-18z M12 16v-4 M12 8h.01',
  key: 'M14.5 3a6.5 6.5 0 0 0-6.2 8.5L3 16.8V21h4.2v-2.2h2.2v-2.2h2.2l1.3-1.3A6.5 6.5 0 1 0 14.5 3z M16.5 7.5h.01',
  layers: 'M12 3 3 7.5l9 4.5 9-4.5z M3 12l9 4.5 9-4.5 M3 16.5 12 21l9-4.5',
  link: 'M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1 M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1',
  list: 'M9 6h11 M9 12h11 M9 18h11 M4.5 6h.01 M4.5 12h.01 M4.5 18h.01',
  lock: 'M7 11V7a5 5 0 0 1 10 0v4 M5 11h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2z',
  minus: 'M5 12h14',
  monitor: 'M4 4h16a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1z M8 20h8 M12 16v4',
  moon: 'M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z',
  more: 'M5 11a1 1 0 1 0 0 2a1 1 0 0 0 0-2z M12 11a1 1 0 1 0 0 2a1 1 0 0 0 0-2z M19 11a1 1 0 1 0 0 2a1 1 0 0 0 0-2z',
  pin: 'M12 17v5 M9 3h6 M10 3v6l-3 4v2h10v-2l-3-4V3',
  plug: 'M9 3v5 M15 3v5 M6 8h12v3a6 6 0 0 1-12 0z M12 17v4',
  play: 'M7 4.5v15l12-7.5z',
  plus: 'M12 5v14 M5 12h14',
  plusCircle: 'M12 3a9 9 0 1 0 0 18a9 9 0 0 0 0-18z M12 8v8 M8 12h8',
  ports: 'M4 9h14 M14 5l4 4-4 4 M20 15H6 M10 11l-4 4 4 4',
  power: 'M12 3v9 M18.4 6.6a9 9 0 1 1-12.8 0',
  pulse: 'M3 12h4l2-5 4 10 2-5h6',
  qr: 'M4 4h6v6H4z M14 4h6v6h-6z M4 14h6v6H4z M14 14h2v2h-2z M18 14h2v2h-2z M14 18h2v2h-2z M18 18h2v2h-2z',
  refresh: 'M20 11a8 8 0 0 0-14.9-3.5 M4 4v4h4 M4 13a8 8 0 0 0 14.9 3.5 M20 20v-4h-4',
  route: 'M6 16a3 3 0 1 0 0 6a3 3 0 0 0 0-6z M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15 M18 2a3 3 0 1 0 0 6a3 3 0 0 0 0-6z',
  rows: 'M4 4h16a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1z M4 14h16a1 1 0 0 1 1 1v4a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-4a1 1 0 0 1 1-1z',
  cards: 'M4 4h6v6H4z M14 4h6v6h-6z M4 14h6v6H4z M14 14h6v6h-6z',
  search: 'M11 4a7 7 0 1 0 0 14a7 7 0 0 0 0-14z M20 20l-4.2-4.2',
  server: 'M4 3h16a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z M4 13h16a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-4a2 2 0 0 1 2-2z M6 7h.01 M6 17h.01',
  shield: 'M12 3l7 3v5c0 4.5-3 8.3-7 10-4-1.7-7-5.5-7-10V6z M9 12l2 2 4-4',
  sliders: 'M21 4h-7 M10 4H3 M21 12h-9 M8 12H3 M21 20h-5 M12 20H3 M14 2v4 M8 10v4 M16 18v4',
  sparkle: 'M12 3v4 M12 17v4 M3 12h4 M17 12h4 M6 6l2.5 2.5 M15.5 15.5L18 18 M6 18l2.5-2.5 M15.5 8.5L18 6',
  square: 'M6 6h12v12H6z',
  star: 'M12 3l2.7 5.6 6.1.9-4.4 4.3 1 6.1L12 17l-5.4 2.9 1-6.1L3.2 9.5l6.1-.9z',
  start: 'M4 4h7v7H4z M13 4h7v7h-7z M4 13h7v7H4z M13 13h7v7h-7z',
  stop: 'M7 5h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2z',
  sun: 'M12 8a4 4 0 1 0 0 8a4 4 0 0 0 0-8z M12 2v2 M12 20v2 M4.9 4.9l1.4 1.4 M17.7 17.7l1.4 1.4 M2 12h2 M20 12h2 M4.9 19.1l1.4-1.4 M17.7 6.3l1.4-1.4',
  terminal: 'M4 17l6-6-6-6 M12 19h8',
  trash: 'M3 6h18 M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2 M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6 M10 11v6 M14 11v6',
  upload: 'M12 21V9 M7 14l5-5 5 5 M5 3h14',
  volume: 'M11 5 6 9H3v6h3l5 4z M15.5 8.5a5 5 0 0 1 0 7 M18.5 5.5a9 9 0 0 1 0 13',
  warning: 'M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z M12 9v4 M12 17h.01',
  window: 'M4 4h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z M2 9h20 M6 6.5h.01 M9 6.5h.01',
};
const ic = (n, cls = '') => `<svg class="ic ${cls}" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="${IC[n] || IC.info}"/></svg>`;

/* ===== programs (monogram tiles, not real logos) ===== */
const PROG = {
  'claude-desktop': { name: 'Claude Desktop', mono: 'C', color: '#C2613F', gui: true, cat: true },
  firefox: { name: 'Firefox', mono: 'F', color: '#8A4FC4', gui: true, cat: true },
  code: { name: 'VS Code', mono: 'VS', color: '#2E73C8', gui: true },
  'libreoffice-writer': { name: 'LibreOffice Writer', mono: 'W', color: '#2F7D5B', gui: true },
  gimp: { name: 'GIMP', mono: 'G', color: '#7A6650', gui: true },
  'claude-code': { name: 'Claude Code', mono: '>_', color: '#4A4945', gui: false, cat: true },
  codex: { name: 'Codex', mono: 'Cx', color: '#3D3C38', gui: false, cat: true },
  'team-notes': { name: 'Team Notes', mono: 'TN', color: '#2F7A8A', gui: true, cat: true },
};
const CATALOG = ['claude-desktop', 'firefox', 'claude-code', 'codex', 'team-notes'];
function prog(id) {
  if (!PROG[id]) PROG[id] = { name: id, mono: (id[0] || '?').toUpperCase(), color: '#7D7A72', gui: true };
  return PROG[id];
}
const appIcon = (pid, cls = '', extra = '') => `<span class="appicon ${cls}" style="--c:${prog(pid).color}" aria-hidden="true">${esc(prog(pid).mono)}${extra}</span>`;
const appCmd = (vm, pid) => (prog(pid).cat ? `pvm app ${vm} ${pid}` : `pvm app ${vm} -- ${pid}`);
const appName = (appId) => prog(appId.split('/')[1]).name;
const appVm = (appId) => appId.split('/')[0];
const pvmMark = (cls = '') => `<span class="pvm-mark ${cls}" aria-hidden="true">p</span>`;

/* ===== scenario data ===== */
/* what `pvm create` leaves a VM while `pvm app config` has not run */
const PVMSET = () => ({ clipboard: 'off', drop: 'off', notifications: 'off', audio: 'out', scale: '1', gpu: 'off', motion: 'default', renderCpus: 2, silence: 'skip', keyring: 'off', passkeys: 'off' });
/* plugin is an app of the catalog: built into pvm, listed by a source and
   downloaded on first use, or a package installed on this computer (local) */
function plugin(id, name, ver, origin, o = {}) {
  return Object.assign({ id, name, ver, origin, overridden: '', installed: !origin.startsWith('source:'), window: true, distros: ['ubuntu', 'debian'], arches: ['amd64', 'arm64'], rec: {}, desc: ['', ''] }, o);
}
function vm(name, o) {
  return Object.assign({ name, state: 'stopped', image: 'ubuntu:26.04', gv: 1, user: 'dev', cpus: 2, mem: 4, disk: 20, used: 5, route: 'default', ip: '', up: 0, qemu: 'default', avx: true, ports: [], snaps: [], apps: [], cli: [], set: PVMSET(), err: null, rec: null }, o);
}
function freshData(scen) {
  const d = {
    vms: [
      vm('dev1', { state: 'running', image: 'ubuntu:26.04', gv: 3, user: 'dev', cpus: 4, mem: 8, disk: 40, used: 17.6, ip: '100.99.1.11', up: 134, avx: true,
        ports: [{ h: 8080, g: 80, udp: false }, { h: 5173, g: 5173, udp: false }],
        snaps: [
          { name: 'before-upgrade', ram: true, build: '11.1', at: ['2 天前', '2 days ago'], size: '6.1 GB' },
          { name: 'clean-install', ram: false, build: '11.1', at: ['3 周前', '3 weeks ago'], size: '2.4 GB' },
        ],
        apps: ['claude-desktop', 'firefox', 'code'], cli: ['claude-code'], set: { ...PVMSET(), clipboard: 'both', drop: 'on', notifications: 'on', keyring: 'host', passkeys: 'host' },
        appState: { 'claude-desktop': { app: '0.9.0', plugin: '0.9.0', migrate: true } } }),
      vm('dev2', { image: 'debian:13', gv: 1, cpus: 2, mem: 4, disk: 20, used: 6.2, route: 'my-sub', ip: '100.99.1.12', apps: ['firefox', 'libreoffice-writer'], set: { ...PVMSET(), clipboard: 'both', drop: 'on' } }),
      vm('apptest', { image: 'ubuntu:24.04', gv: 1, user: 'test', cpus: 2, mem: 4, disk: 30, used: 9.8, route: 'my-failover', ip: '100.99.1.13', qemu: '10.2', avx: false,
        snaps: [{ name: 'fresh', ram: true, build: '10.2', at: ['5 天前', '5 days ago'], size: '3.9 GB' }],
        apps: ['claude-desktop', 'gimp'], cli: ['codex'], set: { ...PVMSET(), clipboard: 'to-guest', drop: 'on', scale: '1.25' } }),
    ],
    defaultVm: 'dev1',
    /* the images pvm create takes; a prepared one has its golden image cached.
       golden lists the baked versions, newest first; old marks one baked by an
       older recipe, and a VM's gv is the version its disk is built on */
    images: [
      { spec: 'ubuntu:26.04', ready: true, base: '620 MB', golden: [{ v: 3, size: '2.9 GB', at: ['6 天前', '6 days ago'], qemu: '11.1', old: false }, { v: 2, size: '2.7 GB', at: ['6 周前', '6 weeks ago'], qemu: '11.0', old: true }] },
      { spec: 'ubuntu:24.04', ready: true, base: '590 MB', golden: [{ v: 1, size: '2.6 GB', at: ['4 个月前', '4 months ago'], qemu: '10.2', old: true }] },
      { spec: 'debian:13', ready: true, base: null, golden: [{ v: 1, size: '2.4 GB', at: ['5 周前', '5 weeks ago'], qemu: '11.0', old: false }] },
      { spec: 'debian:12', ready: false, base: null, golden: [] },
    ],
    defaultImage: 'ubuntu:26.04',
    bakeFail: new Set(),
    keptBuilds: new Set(),
    bootFail: false,
    failedOnce: new Set(),
    cancelDeleteFail: new Set(),
    builds: [
      { tag: '11.1', rec: true, size: '148 MB', at: ['2 周前', '2 weeks ago'] },
      { tag: '10.2', rec: false, size: '139 MB', at: ['4 个月前', '4 months ago'] },
    ],
    defaultBuild: '11.1',
    exits: [
      { name: 'my-exit', kind: 'pvm', server: 'vps.example.com:18443', endpoint: '203.0.113.10:51820', transport: 'udp', tunnel: '100.99.1.2',
        tz: 'auto', tzAuto: 'Asia/Tokyo', locale: 'auto', localeAuto: 'ja_JP.UTF-8', ipMode: 'static', ipScope: 'country',
        base: { ip: '203.0.113.10', place: 'Tokyo, JP' }, test: null, peers: 1 },
      { name: 'my-warp', kind: 'warp', endpoint: '203.0.113.20:2408', account: 'free', tz: 'auto', tzAuto: 'Asia/Singapore', locale: 'auto', localeAuto: 'en_SG.UTF-8', test: null },
      { name: 'my-sub', kind: 'mihomo', src: { type: 'sub', host: 'sub.example.com' },
        nodes: [{ n: 'HK 01', ms: 42, udp: true }, { n: 'HK 02', ms: 47, udp: true }, { n: 'JP 01', ms: 61, udp: false, udpErr: 'udp associate: general SOCKS server failure' }, { n: 'JP 02', ms: 66, udp: true }, { n: 'TW 01', ms: 38, udp: false, udpErr: 'udp associate: command not supported' }, { n: 'US 01', ms: 158, udp: true }],
        chain: ['HK 01', 'JP 01'], auto: '24h', last: { ago: ['3 小时前', '3 hours ago'], ok: true, add: [], del: [] }, missing: null,
        tz: 'auto', tzAuto: 'Asia/Tokyo', locale: 'auto', localeAuto: 'ja_JP.UTF-8', test: null },
    ],
    defaultExit: 'my-exit',
    /* global rules an older pvm left: pvm no longer adds or changes them, but
       they apply, to every VM not on a rule group, until they are cleared */
    legacy: [],
    /* exit groups fail over between exits in order; a rule group is rules a
       VM is routed through in place of an exit, which block what they miss */
    exitGroups: [{ name: 'my-failover', members: ['my-exit', 'my-warp'] }],
    ruleGroups: [{ name: 'my-split', rules: [
      { id: 'g1', type: 'domain-suffix', value: 'example.com', to: 'my-failover' },
      { id: 'g2', type: 'cidr', value: '203.0.113.0/24', to: 'direct' },
      { id: 'g3', type: 'domain-keyword', value: 'docs', to: 'my-sub' },
    ] }],
    /* the creates the daemon keeps that did not finish */
    jobs: [],
    /* where the apps pvm installs in VMs come from */
    sources: [
      { name: 'official', host: 'apps.example.com', builtin: true, apps: 3, synced: ['2 小时前', '2 h ago'], fp: 'SHA256:ExampleOnlyNotARealFingerprint000000000000000', err: '' },
      { name: 'team', host: 'apps.example.com', builtin: false, apps: 1, synced: ['1 天前', '1 d ago'], fp: 'SHA256:ExampleOnlyNotARealFingerprintTeam00000000000', err: 'fetch https://apps.example.com/team/index.json.sig: 404 Not Found' },
    ],
    plugins: [
      plugin('claude-code', 'Claude Code', '1.2.0', 'source:official', { installed: true, window: false, desc: ['Anthropic 的终端编程助手', 'Anthropic’s coding agent for the terminal'] }),
      plugin('claude-desktop', 'Claude Desktop', '1.1.0', 'source:official', { installed: true, rec: { clipboard: 'both', keyring: 'host' }, desc: ['Anthropic 的桌面应用（Linux 测试版）', 'Anthropic’s desktop app (Linux beta)'] }),
      plugin('codex', 'Codex', '1.0.0', 'source:official', { window: false, desc: ['OpenAI 的终端编程助手', 'OpenAI’s coding agent for the terminal'] }),
      plugin('firefox', 'Firefox', 'builtin', 'builtin', { desc: ['Mozilla 的网页浏览器', 'Mozilla’s web browser'] }),
      plugin('gedit', 'gedit', '1.0.1', 'local', { overridden: 'builtin', desc: ['GNOME 文本编辑器，来自本机安装的软件包', 'GNOME text editor, from a package installed on this computer'] }),
      plugin('team-notes', 'Team Notes', '0.3.0', 'source:team', { rec: { clipboard: 'both', notifications: 'on' }, desc: ['team 来源的共享笔记应用', 'A shared notes app of the team source'] }),
      plugin('thunar', 'Thunar', 'builtin', 'builtin', { desc: ['Xfce 文件管理器', 'Xfce file manager'] }),
    ],
    ws: [
      { id: 'my-project', vm: 'dev1', mode: 'mount', host: 'D:\\work\\my-project', guest: '/workspace/my-project', last: null },
      { id: 'notes', vm: 'dev2', mode: 'sync', host: 'D:\\work\\notes', guest: '/workspace/notes', last: ['12 分钟前', '12 min ago'] },
      { id: 'site', vm: 'apptest', mode: 'copy', host: 'D:\\work\\site', guest: '/workspace/site', last: ['昨天', 'yesterday'] },
    ],
    favs: ['dev1/claude-desktop', 'dev1/code', 'dev2/firefox'],
    recent: ['dev1/claude-desktop', 'dev1/firefox', 'apptest/claude-desktop', 'dev2/libreoffice-writer'],
    order: [],
    shortcuts: [
      { id: 'sc1', app: 'dev1/claude-desktop', name: 'Claude Desktop (dev1)', desk: true, start: true },
      { id: 'sc2', app: 'apptest/claude-desktop', name: 'Claude Desktop (apptest)', desk: true, start: false },
    ],
    tasks: [],
    ver: { desktop: '1.5.2', cli: '1.5.2', daemon: '1.5.2' },
    accel: 'WHPX',
    update: '1.6.0',
    /* the installer of the update is downloaded and checked */
    updateReady: false,
    settings: { ask: false, daemonLogin: true, appLogin: true, theme: 'system', explorer: true },
  };
  d.tasks.push(
    histTask(['测试 my-exit', 'Test my-exit'], { type: 'exit', id: 'my-exit' }, ['pvm exit test my-exit --speed'], ['昨天', 'yesterday'],
      ['probing my-exit (udp) ...', 'handshake ok, 38 ms', 'public ip 203.0.113.10 (Tokyo, JP)', 'download 182 Mbit/s, upload 41 Mbit/s']),
    histTask(['启动 dev1', 'Start dev1'], { type: 'vm', id: 'dev1' }, ['pvm start dev1'], ['2 小时前', '2 h ago'],
      ['starting dev1 (QEMU 11.1, WHPX)', 'waiting for SSH ... ok', 'waiting for the agent ... ok', 'dev1 is running']),
  );
  const g = (n) => d.vms.find((v) => v.name === n);
  if (scen === 'empty') {
    Object.assign(d, { vms: [], defaultVm: null, builds: [], defaultBuild: null, exits: [], defaultExit: 'direct', legacy: [], exitGroups: [], ruleGroups: [], ws: [], favs: [], recent: [], shortcuts: [], tasks: [], accel: 'TCG', defaultImage: null });
    d.images.forEach((i) => { Object.assign(i, { ready: false, golden: [], base: null }); });
  }
  if (scen === 'errors') {
    /* the first bake of ubuntu:26.04 fails and keeps its build VM; a new VM's first boot fails once */
    d.images.forEach((i) => { Object.assign(i, { ready: false, golden: [], base: null }); });
    d.bakeFail.add('ubuntu:26.04');
    d.bootFail = true;
    d.failedOnce.add('apptest');
    Object.assign(g('dev2'), { state: 'failed', rec: { kind: 'restart', hint: 'provisioning stopped: the vm could not reach its exit my-sub; test the exit, then start dev2 again' } });
    g('apptest').rec = { kind: 'recreate', hint: setupHint('apptest') };
    /* two creates the daemon kept: dev3 stopped with the daemon after its disk
       and route, lab failed while it baked its image */
    d.vms.push(vm('dev3', { image: 'debian:13', gv: 1, cpus: 2, mem: 4, disk: 20, used: 3.1, route: 'my-warp', ip: '100.99.1.14' }));
    d.failedOnce.add('dev3');
    d.failedOnce.add('lab');
    /* the cancel of dev3 goes through, but deleting the VM with it fails */
    d.cancelDeleteFail.add('dev3');
    const req = (name, image, exit, progs) => ({ name, image, user: 'dev', cpus: 2, mem: 4, disk: 20, exit, qemu: 'default', set: PVMSET(), progs: Object.fromEntries(CATALOG.map((p) => [p, progs.includes(p)])) });
    d.jobs = [
      { name: 'dev3', status: 'interrupted', req: req('dev3', 'debian:13', 'my-warp', ['claude-code']), done: ['image', 'disk', 'route'], at: 'boot', error: 'interrupted by daemon or host restart; resume to continue', vmCreated: true, ago: ['5 小时前', '5 h ago'] },
      { name: 'lab', status: 'failed', req: req('lab', 'ubuntu:24.04', 'default', []), done: [], at: 'image', error: 'bake: installing packages failed: temporary failure resolving the package mirror (exit status 100)', vmCreated: false, ago: ['24 分钟前', '24 min ago'] },
    ];
  }
  if (scen === 'legacy') {
    d.legacy = [
      { id: 'l1', type: 'domain-suffix', value: 'example.com', to: 'my-sub' },
      { id: 'l2', type: 'domain-keyword', value: 'ads', to: 'noexit' },
      { id: 'l3', type: 'domain-suffix', value: 'example.org', to: 'my-failover' },
      { id: 'l4', type: 'cidr', value: '203.0.113.0/24', to: 'direct' },
      { id: 'l5', type: 'domain-suffix', value: 'corp.example.com', to: 'internal' },
    ];
  }
  if (scen === 'fail') {
    const v = g('dev1');
    Object.assign(v, { state: 'stopped', up: 0, qemu: '11.0' });
  }
  if (scen === 'nodegone') {
    const e = d.exits.find((x) => x.name === 'my-sub');
    e.nodes = [{ n: 'HK 02', ms: 47, udp: true }, { n: 'JP 01', ms: 61, udp: false, udpErr: 'udp associate: general SOCKS server failure' }, { n: 'JP 02', ms: 66, udp: true }, { n: 'SG 01', ms: 74, udp: true }, { n: 'TW 01', ms: 38, udp: false, udpErr: 'udp associate: command not supported' }, { n: 'US 01', ms: 158, udp: true }];
    e.missing = 'HK 01';
    e.last = { ago: ['20 分钟前', '20 min ago'], ok: true, add: ['SG 01'], del: ['HK 01'] };
    d.ver.daemon = '1.5.1';
  }
  d.order = allAppIds(d);
  return d;
}
/* bakeDone records a new golden version, the newest of its image */
function bakeDone(img) {
  const d = D();
  img.golden.unshift({ v: (img.golden.length ? img.golden[0].v : 0) + 1, size: '2.9 GB', at: ['刚刚', 'just now'], qemu: d.defaultBuild || '11.1', old: false });
  if (!img.base) img.base = img.spec.startsWith('debian') ? '410 MB' : '620 MB';
  img.ready = true;
}
function histTask(title, obj, cmds, ago, out) {
  return { id: nid('t'), title, obj, cmds, steps: [], i: 0, pct: 1, state: 'done', ago, out: out.map((s) => ({ k: '', s })), kind: 'hist', listeners: [] };
}
function allAppIds(d) {
  const ids = [];
  d.vms.forEach((v) => v.apps.forEach((a) => ids.push(`${v.name}/${a}`)));
  return ids;
}

/* ===== state ===== */
const S = {
  scen: 'normal',
  d: null,
  ui: {
    view: 'apps', vm: null, vmTab: 'overview', exitSel: 'my-exit', exitsTab: 'exits', vmLayout: 'rows',
    appQ: '', appVm: 'all', appGroup: 'flat', launcher: false, launchQ: '', drawer: false, openTask: null,
    winHidden: false, winMax: false, deskSel: null, nodeQ: '', diag: null, diagVm: 'dev1', create: null,
    createForm: null, runOut: false, outOpen: {}, testOpt: {}, ruleSel: '', rulesDrafts: {}, plQ: '', plShow: 'all',
  },
  /* the last create request under each name, kept for a retry */
  creates: {},
  launches: [],
  appWins: [],
  z: 30,
};
const D = () => S.d;
const getVm = (n) => D().vms.find((v) => v.name === n);
const getExit = (n) => D().exits.find((e) => e.name === n);
const getGroup = (n) => D().exitGroups.find((g) => g.name === n);
const getRuleGroup = (n) => D().ruleGroups.find((g) => g.name === n);
const getPlugin = (id) => D().plugins.find((p) => p.id === id);
const getJob = (n) => D().jobs.find((j) => j.name === n);
/* routeExit is the exit a route's traffic leaves by for its time zone and
   address: an exit group's primary; a rule group has none of its own */
const routeExit = (n) => (getGroup(n) ? getGroup(n).members[0] : n);
const vmBuild = (v) => (v.qemu === 'default' ? D().defaultBuild : v.qemu);
const buildOk = (tag) => !!tag && D().builds.some((b) => b.tag === tag);
const vmExit = (v) => (v.route === 'default' ? D().defaultExit : v.route);
const isFav = (id) => D().favs.includes(id);
const runningTasks = () => D().tasks.filter((t) => t.state === 'run');
const taskFor = (type, id) => D().tasks.find((t) => t.state === 'run' && t.obj && t.obj.type === type && t.obj.id === id);
function exitLabel(n) {
  if (n === 'direct') return L('直连', 'direct');
  if (n === 'noexit') return L('不联网', 'noexit');
  return n;
}
function kindLabel(k) {
  return { pvm: 'pvm-exit', warp: 'WARP', mihomo: 'Mihomo' }[k] || k;
}

/* ===== tasks: one ticker drives every running task ===== */
let ticker = 0;
function startTask(spec) {
  const now = performance.now();
  const t = {
    id: nid('t'), kind: spec.kind || 'task', title: spec.title, obj: spec.obj || null, cmds: spec.cmds || [], steps: spec.steps || [],
    i: 0, t0: now, began: now, ended: 0, pct: 0, state: 'run', out: [], ago: ['刚刚', 'just now'], listeners: [],
    onDone: spec.onDone, onFail: spec.onFail, onStep: spec.onStep, err: null,
    /* commands that report their steps: see steps.js */
    trees: spec.trees || null, cmdTimes: [], failCmd: -1, failPath: '', error: '', remaining: [], vmCreated: false, stopAfter: null,
  };
  D().tasks.unshift(t);
  if (t.trees) enterPhase(t, now);
  if (!ticker) ticker = window.setInterval(tick, 100);
  renderChrome();
  return t;
}
/* enterPhase starts the phase a stepped task is at, unless it was asked to stop
   after the command before it */
function enterPhase(t, now) {
  const st = t.steps[t.i];
  if (!st || st.begun) return true;
  if (t.stopAfter !== null && (st.c || 0) !== t.stopAfter) { stopRemaining(t, st, now); return false; }
  st.begun = true;
  stepBegin(t, st, now);
  return true;
}
const outLine = (s, c) => (typeof s === 'string' ? { k: /^(error|E:)/.test(s) ? 'e' : s.startsWith('hint') ? 'w' : '', s, c } : { ...s, c });
function emit(t, ev) {
  t.listeners.slice().forEach((fn) => { try { fn(ev, t); } catch (e) { console.error(e); } });
}
function tick() {
  const now = performance.now();
  let any = false;
  for (const t of D().tasks) {
    if (t.state !== 'run') continue;
    any = true;
    const st = t.steps[t.i];
    if (!st) { finishTask(t); continue; }
    if (t.trees && !enterPhase(t, now)) continue;
    const frac = st.ms ? Math.min(1, (now - t.t0) / st.ms) : 1;
    if (t.trees) {
      stepTick(t, st, frac, now);
      t.pct = Math.max(t.pct, stepPct(t));
    } else t.pct = (t.i + frac) / t.steps.length;
    if (frac >= 1) {
      if (st.fail) {
        if (t.trees) stepFail(t, st, now);
        (st.fail.out || []).forEach((s) => t.out.push(outLine(s, st.c || 0)));
        t.state = 'fail';
        t.err = st.fail.msg;
        t.ended = now;
        if (t.onFail) t.onFail(t);
        emit(t, 'fail');
        renderAll();
        continue;
      }
      (st.out || []).forEach((s) => t.out.push(typeof s === 'string' ? { k: '', s, c: st.c || 0 } : { ...s, c: st.c || 0 }));
      if (t.trees) stepEnd(t, st, now);
      t.i += 1;
      t.t0 = now;
      if (t.i >= t.steps.length) { finishTask(t); continue; }
      if (t.trees && !enterPhase(t, now)) continue;
      if (t.onStep) t.onStep(t.i, t);
      emit(t, 'step');
      patchTask(t);
    }
    paintProgress(t);
  }
  paintLaunches();
  if (!any) { window.clearInterval(ticker); ticker = 0; }
}
function finishTask(t) {
  t.state = 'done';
  t.pct = 1;
  t.ended = performance.now();
  if (t.onDone) t.onDone(t);
  emit(t, 'done');
  renderAll();
}
function cancelTask(t, line) {
  if (!t || t.state !== 'run') return;
  t.state = 'cancelled';
  t.out.push({ k: 'w', s: line || 'cancelled' });
  emit(t, 'cancel');
  renderAll();
}
function paintProgress(t) {
  $$(`[data-tp="${t.id}"]`).forEach((el) => { el.style.width = `${Math.round(t.pct * 100)}%`; });
  const label = t.steps[t.i] ? P(t.steps[t.i].label) : '';
  $$(`[data-ts="${t.id}"]`).forEach((el) => { if (el.textContent !== label) el.textContent = label; });
  if (t.trees) paintSteps(t);
}
const progressBar = (t, cls = '') => (t ? `<div class="progress ${cls}" role="progressbar" aria-label="${esc(P(t.title))}" aria-valuemin="0" aria-valuemax="100"><i data-tp="${t.id}" style="width:${Math.round(t.pct * 100)}%"></i></div>` : '');
const steps = (arr) => arr.map(([zh, en, ms, out, extra]) => Object.assign({ label: [zh, en], ms, out: out || [] }, extra || {}));

/* ===== VM start, shared by every launch that needs it ===== */
function startVm(v) {
  const running = taskFor('vm', v.name);
  if (running && running.kind === 'vmstart') return running;
  const tag = vmBuild(v);
  /* a missing build fails at once; a start does not run a failed first-boot setup again */
  const fail = !buildOk(tag) ? missingBuildFailure(v.name, tag) : v.rec && v.rec.kind === 'recreate' ? firstBootFailure(v.name) : null;
  v.state = 'starting';
  v.err = null;
  return startTask({
    kind: 'vmstart', title: [`启动 ${v.name}`, `Start ${v.name}`], obj: { type: 'vm', id: v.name }, cmds: [`pvm start ${v.name}`],
    trees: [startTree()], steps: startPhases(v.name, 0, { tag, fail }),
    onDone() { Object.assign(v, { state: 'running', up: 0, err: null, rec: null }); },
    onFail(t2) { if (v.state !== 'failed') { v.state = 'stopped'; v.err = { msg: t2.err, task: t2.id }; } },
  });
}
/* startAgain starts a VM that did not finish starting: one that still runs is stopped first */
function startAgain(v) {
  if (!v || taskFor('vm', v.name)) return;
  if (v.state !== 'failed') { startVm(v); renderAll(); return; }
  startTask({
    kind: 'vmstart', title: [`重新启动 ${v.name}`, `Start ${v.name} again`], obj: { type: 'vm', id: v.name }, cmds: [`pvm stop ${v.name}`, `pvm start ${v.name}`], trees: [null, startTree()],
    steps: [{ c: 0, label: ['停止', 'Stopping'], ms: 700, out: [`stopped ${v.name}`], begin: () => { v.state = 'stopping'; }, end: () => { v.state = 'stopped'; } }, ...startPhases(v.name, 1, { tag: vmBuild(v) })],
    onDone() { Object.assign(v, { state: 'running', up: 0, err: null, rec: null }); },
  });
  renderAll();
}
function stopVm(v) {
  v.state = 'stopping';
  return startTask({
    kind: 'vmstop', title: [`停止 ${v.name}`, `Stop ${v.name}`], obj: { type: 'vm', id: v.name }, cmds: [`pvm stop ${v.name}`],
    steps: steps([['关闭应用窗口', 'Closing app windows', 500, ['xpra: detached']], ['关机', 'Shutting down', 1100, [`${v.name} stopped`]]]),
    onDone() {
      v.state = 'stopped'; v.up = 0;
      S.appWins = S.appWins.filter((w) => appVm(w.app) !== v.name);
    },
  });
}

/* ===== launching an app (the key flow) ===== */
function launch(appId, src, opts = {}) {
  const vmName = appVm(appId);
  const pid = appId.split('/')[1];
  const v = getVm(vmName);
  const card = src !== 'page';
  if (!v || (src !== 'cmd' && !v.apps.includes(pid))) {
    if (!card) return null;
    const g = { id: nid('l'), app: appId, vm: vmName, prog: pid, src, card, state: 'gone', stage: 0 };
    S.launches.push(g);
    renderCards();
    return g;
  }
  const open = S.appWins.find((w) => w.app === appId);
  if (open && !opts.newWin && src !== 'cmd') {
    open.min = false;
    open.z = ++S.z;
    renderAppWins();
    renderTaskbar();
    return null;
  }
  const busy = S.launches.find((x) => x.app === appId && (x.state === 'run' || x.state === 'ask'));
  if (busy && !opts.newWin && src !== 'cmd') return busy;
  bumpRecent(appId);
  const l = { id: nid('l'), app: appId, vm: vmName, prog: pid, src, card, state: 'run', stage: 0, startTask: null, appTask: null, newWin: !!opts.newWin, cmd: opts.cmd || null, direct: false };
  const stopped = v.state === 'stopped' || v.state === 'stopping';
  if (stopped && D().settings.ask && !opts.confirmed) {
    if (['desk', 'start', 'tray'].includes(src)) {
      l.state = 'ask';
      S.launches.push(l);
      renderCards();
      return l;
    }
    openDlg('askStart', { appId, src });
    return null;
  }
  S.launches.push(l);
  proceed(l);
  return l;
}
function proceed(l) {
  const v = getVm(l.vm);
  if (!v) { l.state = 'gone'; renderCards(); return; }
  l.state = 'run';
  l.err = null;
  if (v.state === 'failed') {
    l.state = 'fail';
    l.err = [`${v.name} 没有完成启动`, `${v.name} didn't finish starting`];
    l.failTask = null;
    renderCards();
    renderView();
    return;
  }
  if (v.state === 'running') {
    l.direct = true;
    appStage(l);
  } else if (v.state === 'stopping') {
    /* wait for the stop to finish, then start it again */
    l.direct = false;
    l.stage = 1;
    l.startTask = null;
    const st = taskFor('vm', v.name);
    if (st) st.listeners.push((ev) => { if (ev === 'done' && l.state === 'run' && !l.startTask) proceed(l); });
  } else {
    l.direct = false;
    l.stage = 1;
    const t = startVm(v);
    l.startTask = t;
    const fn = (ev) => {
      if (l.state !== 'run' || l.startTask !== t) return;
      if (ev === 'done') appStage(l);
      if (ev === 'fail') { l.state = 'fail'; l.err = t.err; l.failTask = t.id; renderCards(); }
      if (ev === 'step') renderCard(l);
    };
    t.listeners.push(fn);
  }
  renderCards();
  renderView();
}
function appStage(l) {
  const p = prog(l.prog);
  l.stage = 2;
  l.appTask = startTask({
    kind: 'app', title: [`打开 ${p.name}`, `Open ${p.name}`], obj: { type: 'app', id: l.app, vm: l.vm }, cmds: [l.cmd || appCmd(l.vm, l.prog)],
    steps: [
      { label: [`正在打开 ${p.name}…`, `Opening ${p.name}…`], ms: 750, out: [`${l.prog}: started in ${l.vm}`] },
      { label: ['正在连接窗口…', 'Connecting the window…'], ms: 600, out: ['xpra: attached, 1 window'] },
    ],
    onStep() { l.stage = 3; renderCard(l); },
    onDone() {
      l.state = 'done';
      l.stage = 4;
      openAppWindow(l.app);
      renderCard(l);
      window.setTimeout(() => dropCard(l), reduced() ? 900 : 1300);
    },
  });
  renderCard(l);
}
function cancelLaunch(l) {
  const p = prog(l.prog);
  if (l.stage <= 1 && l.startTask && l.startTask.state === 'run') {
    const rec = histTask([`打开 ${p.name}`, `Open ${p.name}`], { type: 'app', id: l.app, vm: l.vm }, [l.cmd || appCmd(l.vm, l.prog)], ['刚刚', 'just now'], []);
    rec.state = 'cancelled';
    rec.out = [{ k: 'w', s: `cancelled before ${l.prog} started; ${l.vm} keeps starting` }];
    D().tasks.unshift(rec);
  } else if (l.appTask) {
    cancelTask(l.appTask, `cancelled; stopped ${l.prog} in ${l.vm}`);
  }
  l.state = 'cancel';
  renderAll();
  window.setTimeout(() => dropCard(l), 2600);
}
function dropCard(l) {
  const el = $(`#card-${l.id}`);
  const done = () => { S.launches = S.launches.filter((x) => x !== l); renderCards(); renderView(); };
  if (el && !reduced()) { el.classList.add('leaving'); window.setTimeout(done, 300); } else done();
}
function bumpRecent(appId) {
  const r = D().recent.filter((x) => x !== appId);
  r.unshift(appId);
  D().recent = r.slice(0, 6);
}
function openAppWindow(appId) {
  const n = S.appWins.length;
  S.appWins.push({ id: nid('w'), app: appId, x: 120 + (n % 5) * 36, y: 70 + (n % 5) * 30, z: ++S.z, min: false });
  renderAppWins();
  renderTaskbar();
}
const launchFor = (appId) => S.launches.find((l) => l.app === appId && (l.state === 'run' || l.state === 'fail'));
