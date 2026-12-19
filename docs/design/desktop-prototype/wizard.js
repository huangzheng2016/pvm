/* ===== Create: a wizard of steps =====
   The route picked first carries every download on the way and the VM itself,
   so it has to pass a test before the wizard goes on. A preset of App settings
   goes straight to the review; Custom sets them in two steps of its own. */
const CW_STEPS = ['exit', 'qemu', 'image', 'basics', 'apps', 'preset', 'function', 'security', 'review'];
const CW_OWN = ['function', 'security'];
const CW_NAMES = {
  exit: ['出口', 'Exit'], qemu: ['QEMU 核心', 'QEMU core'], image: ['操作系统', 'System'], basics: ['基础配置', 'Basics'], apps: ['安装应用', 'Apps'],
  preset: ['应用设置', 'App settings'], function: ['功能性', 'Functionality'], security: ['安全性', 'Security'], review: ['确认创建', 'Review'],
};
const CW_TITLES = {
  exit: ['选择上网线路', 'Choose the route to the internet'], qemu: ['选择 QEMU 核心', 'Choose the QEMU core'], image: ['选择操作系统', 'Choose the operating system'],
  basics: ['基础配置', 'Basic configuration'], apps: ['安装应用', 'Install apps'], preset: ['应用设置', 'App settings'], function: ['功能性', 'Functionality'],
  security: ['安全性', 'Security'], review: ['即将创建的虚拟机', 'Review the new VM'],
};
/* the builds this pvm pins for the host, and what each build can do */
const PINNED = [{ tag: '11.1', rec: true, mb: 72 }, { tag: '11.0', rec: false, mb: 70 }];
const CAPS = { '11.1': { perf: true, virgl: true }, '11.0': { perf: true, virgl: false }, '10.2': { perf: false, virgl: false } };
/* Firefox comes with every VM: it is not one to pick */
const CW_BUILTIN = ['firefox'];
/* the settings a preset sets, in the order its card says them */
const CW_KEYS = ['clipboard', 'drop', 'notifications', 'audio', 'keyring', 'passkeys', 'gpu', 'motion'];

const cwFlow = (f) => CW_STEPS.filter((s) => f.mode === 'custom' || !CW_OWN.includes(s));
const cwTask = (id) => (id ? D().tasks.find((t) => t.id === id) : null);
const cwRunning = (id) => { const t = cwTask(id); return !!t && t.state === 'run'; };

function cwDefaults() {
  const d = D();
  const f = createDefaults();
  const def = d.defaultExit;
  return Object.assign(f, {
    step: 'exit', reached: 0, dir: '', exit: def && def !== 'noexit' ? 'default' : '', check: null, testOut: false,
    qemu: d.defaultBuild || '', qget: null, imgTab: 'rec', user: f.name, userTouched: false,
    progs: {}, dl: {}, sync: null, autoSynced: false, mode: 'pvm', own: null, carried: null,
  });
}
/* cwFill fills the wizard in with a request kept from a VM that was deleted */
function cwFill(r) {
  const f = Object.assign(cwDefaults(), {
    name: r.name, image: r.image, user: r.user, userTouched: true, cpus: r.cpus, mem: r.mem, disk: r.disk,
    exit: r.exit || 'default', qemu: r.qemu === 'default' ? D().defaultBuild : r.qemu, progs: { ...r.progs }, filledFrom: r.name,
    carried: { scale: r.set.scale, renderCpus: r.set.renderCpus, silence: r.set.silence },
  });
  f.mode = ['pvm', 'desktop', 'strict'].find((m) => CW_KEYS.every((k) => String(cwPreset(f, m)[k]) === String(r.set[k]))) || 'custom';
  f.own = f.mode === 'custom' ? { ...PVMSET(), ...r.set } : null;
  f.reached = CW_STEPS.length - 1;
  f.imgTab = cwImages().other.some((i) => i.spec === r.image) ? 'other' : 'rec';
  return f;
}

/* ---- what the steps pick ---- */
const cwRoute = (f) => (f.exit === 'default' ? D().defaultExit : f.exit);
const cwBuild = (f) => D().builds.find((b) => b.tag === f.qemu);
const cwPerf = (f) => D().accel !== 'TCG' && !!(CAPS[f.qemu] || {}).perf;
const cwVirgl = (f) => !!(CAPS[f.qemu] || {}).virgl;
const cwDistro = (spec) => spec.split(':')[0];
const cwFits = (f, pid) => { const p = getPlugin(pid); return !p || !p.distros || !f.image || p.distros.includes(cwDistro(f.image)); };
const cwApps = (f) => CATALOG.filter((pid) => f.progs[pid] && getPlugin(pid) && !CW_BUILTIN.includes(pid) && cwFits(f, pid));
const cwKeyring = (f) => cwApps(f).some((pid) => (getPlugin(pid).rec || {}).keyring === 'host');
function cwPreset(f, m) {
  const base = { ...PVMSET(), ...(f.carried || {}) };
  const motion = cwPerf(f) ? 'default' : 'reduce';
  if (m === 'desktop') return { ...base, clipboard: 'both', drop: 'on', notifications: 'on', audio: 'out', keyring: 'host', passkeys: 'host', gpu: cwVirgl(f) ? 'gl' : 'off', motion };
  if (m === 'pvm') return { ...base, clipboard: 'off', drop: 'off', notifications: 'on', audio: 'out', keyring: cwKeyring(f) ? 'host' : 'off', passkeys: 'off', gpu: 'off', motion };
  return { ...base, clipboard: 'off', drop: 'off', notifications: 'off', audio: 'off', keyring: 'off', passkeys: 'off', gpu: 'off', motion: 'reduce' };
}
function cwSet(f) {
  const s = f.mode === 'custom' ? f.own || cwPreset(f, 'pvm') : cwPreset(f, f.mode);
  return s.gpu === 'gl' && !cwVirgl(f) ? { ...s, gpu: 'off' } : s;
}
const cwRecs = (f) => recommendations(cwApps(f));
/* cwVersion compares two versions number by number, as 26.04 against 24.04 */
function cwVersion(a, b) {
  const pa = a.split('.');
  const pb = b.split('.');
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const x = (Number(pa[i]) || 0) - (Number(pb[i]) || 0);
    if (x) return x;
  }
  return 0;
}
/* the newest version of each system is recommended, the others are Other */
function cwImages() {
  const best = {};
  D().images.forEach((i) => {
    const [dist, ver] = i.spec.split(':');
    if (!best[dist] || cwVersion(ver, best[dist].spec.split(':')[1]) > 0) best[dist] = i;
  });
  const rec = Object.values(best);
  const other = D().images.filter((i) => !rec.includes(i)).sort((a, b) => a.spec.localeCompare(b.spec) || cwVersion(b.spec.split(':')[1], a.spec.split(':')[1]));
  return { rec, other };
}
const cwImageName = (spec) => { const [dist, ver] = spec.split(':'); return `${dist[0].toUpperCase()}${dist.slice(1)} ${ver}`; };
function cwImageState(i) {
  if (i.ready) return [L('已准备好', 'Prepared'), 'ok'];
  return i.base ? [L('已下载；创建时准备', 'Downloaded; prepared as the VM is created'), 'info'] : [L('创建时下载并准备', 'Downloaded and prepared as the VM is created'), 'line'];
}
const cwUserError = (u) => (/^[a-z_][a-z0-9_-]{0,31}$/.test(u) ? '' : L('只能用小写字母、数字、- 和 _，以字母或 _ 开头，最多 32 个字符。', 'Use lowercase letters, digits, - and _, at most 32, starting with a letter or _.'));

/* ---- the test of the route ---- */
const cwPassed = (f) => !!f.check && f.check.via === f.exit && (cwTask(f.check.task) || {}).state === 'done';
/* cwDown are the routes the scene has down: my-sub stops answering when VMs fail */
const cwDown = (n) => S.scen === 'errors' && n === 'my-sub';
const cwMs = (n) => 18 + ([...n].reduce((a, c) => a + c.charCodeAt(0), 0) % 60);
function cwTestPlan(via) {
  const target = via === 'default' ? D().defaultExit : via;
  const probe = (n) => {
    const g = getGroup(n);
    const up = g ? g.members.some((m) => !cwDown(m)) : n === 'direct' || !cwDown(n);
    return up ? `  ${n}: ok (${cwMs(n)}ms)` : `  ${n}: failed (dial tcp ${(getExit(n) || {}).endpoint || n}: i/o timeout)`;
  };
  const counted = (kind, name, list, what) => {
    const lines = list.map(probe);
    const n = lines.filter((l) => l.includes(': ok (')).length;
    return { out: [`testing ${kind} ${name} (${list.join(', ')})...`, ...lines, ...(n ? [`${kind} ${name}: ${n} of ${lines.length} ${what} reachable`] : [])], fail: n ? '' : `${kind} "${name}" has no reachable ${what.replace('(s)', 's')}` };
  };
  if (target === 'direct') return { out: [`direct internet reachability: ok (${cwMs('direct')}ms)`], fail: '' };
  const g = getGroup(target);
  if (g) return counted('exit group', target, g.members, 'member(s)');
  const rg = getRuleGroup(target);
  if (rg) {
    const to = [...new Set(rg.rules.map((r) => r.to).filter((x) => x !== 'noexit' && x !== 'direct' && x !== 'internal'))];
    return counted('split-rule group', target, to.length ? to : ['direct'], 'target(s)');
  }
  const e = getExit(target);
  if (!e) return { out: [], fail: `exit, exit group, or split-rule group "${target}" not found` };
  if (cwDown(target)) return e.kind === 'mihomo' ? { out: [`probing ${target} through a Mihomo core on this host...`], fail: `none of the nodes of ${target} answered` } : { out: [`dialing ${target} (${e.endpoint})...`], fail: `cannot reach ${target}: dial tcp ${e.endpoint}: i/o timeout` };
  return { out: e.kind === 'mihomo' ? [`probing ${target} through a Mihomo core on this host...`, '  HK 01 ok  42 ms  udp=ok', 'egress=ok: public exit ip=203.0.113.30 country=JP'] : ['wireguard handshake: ok', 'tcp probe: ok (22 ms)', 'udp probe: ok (24 ms)', 'icmp probe: ok (21 ms)'], fail: '' };
}
function cwTest(f) {
  const via = f.exit;
  if (!via || (f.check && f.check.via === via && cwRunning(f.check.task))) return;
  const plan = cwTestPlan(via);
  const t = startTask({ kind: 'task', title: [`测试出口 ${via}`, `Test exit ${via}`], obj: { type: 'cwtest', id: via }, cmds: [`pvm exit test ${via}`],
    steps: steps([['测试连通性', 'Testing reachability', 1500, plan.out, plan.fail ? { fail: { msg: [plan.fail, plan.fail], out: plan.out.concat(`error: ${plan.fail}`) } } : {}]]),
    onDone: () => renderView(), onFail: () => renderView() });
  f.check = { via, task: t.id };
  f.testOut = false;
  renderAll();
}
/* cwSummary says how a test that passed went: how many members or targets of a
   group answered, or how fast the route did */
function cwSummary(t) {
  const lines = (t.out || []).map((o) => o.s).concat(...t.steps.map((s) => s.out || []));
  for (const line of [...lines].reverse()) {
    const m = /(\d+) of (\d+) (?:member|target|node)/.exec(line);
    if (m) return L(`可以连通 · ${m[2]} 个中有 ${m[1]} 个响应`, `Reachable · ${m[1]} of ${m[2]} answer`);
  }
  for (const line of lines) {
    const m = /\bok\b\D*?(\d+)\s?ms/.exec(line);
    if (m) return L(`可以连通 · ${m[1]} ms`, `Reachable · ${m[1]} ms`);
  }
  return L('可以连通', 'Reachable');
}
/* An exit group or a rule group is tested from the Exits screen the same way:
   pvm exit test <group> tries each member, or each route its rules send to */
const groupTesting = (name) => D().tasks.find((t) => t.state === 'run' && t.obj && t.obj.type === 'grouptest' && t.obj.id === name);
function groupTest(name) {
  if (groupTesting(name)) return;
  const plan = cwTestPlan(name);
  startTask({ kind: 'task', title: [`测试出口 ${name}`, `Test exit ${name}`], obj: { type: 'grouptest', id: name }, cmds: [`pvm exit test ${name}`],
    steps: steps([['测试连通性', 'Testing reachability', 1500, plan.out, plan.fail ? { fail: { msg: [plan.fail, plan.fail], out: plan.out.concat(`error: ${plan.fail}`) } } : {}]]),
    onDone: () => renderView(), onFail: () => renderView() });
  renderAll();
}
/* groupTestOut is the output of a group's last test, under its detail */
function groupTestOut(name) {
  const t = D().tasks.find((x) => x.obj && x.obj.type === 'grouptest' && x.obj.id === name);
  if (!t) return '';
  const state = t.state === 'run' ? L('运行中', 'Running') : t.state === 'done' ? L('完成', 'Done') : L('失败', 'Failed');
  return `<div class="block"><div class="block-head"><h3>${L('测试', 'Test')} <code>pvm exit test ${esc(name)}</code></h3><span class="chip ${t.state === 'done' ? 'chip--ok' : t.state === 'run' ? 'chip--info' : 'chip--danger'}">${state}</span></div>
    <pre class="term" tabindex="0" lang="en">${(t.out || []).map((o) => esc(o.s)).join('\n') || '…'}</pre></div>`;
}
/* stop cancels a test, a download or a sync at once, as StopTask does */
function cwStop(id) {
  const t = cwTask(id);
  if (t && t.state === 'run') cancelTask(t, 'cancelled');
}

/* ---- blocks: why the wizard cannot go on ---- */
function cwBlock(f, s) {
  if (s === 'exit') {
    if (!f.exit) return L('请先选择线路。', 'Pick a route first.');
    if (f.check && f.check.via === f.exit && cwRunning(f.check.task)) return L('请等待测试结束。', 'Wait for the test to end.');
    return cwPassed(f) ? '' : L('请先测试线路。', 'Test the route first.');
  }
  if (s === 'qemu') {
    if (f.qget && cwRunning(f.qget.task)) return L('请等待下载完成，或取消下载。', 'Wait for the download, or cancel it.');
    return cwBuild(f) ? '' : L('请选择 QEMU 构建。', 'Pick a QEMU build.');
  }
  if (s === 'image') return f.image ? '' : L('请选择系统。', 'Pick a system.');
  if (s === 'basics') return nameError(f.name) || cwUserError(f.user) ? L('请检查上面的字段。', 'Check the fields above.') : '';
  if (s === 'apps') {
    if (f.sync && cwRunning(f.sync)) return L('请等待同步完成，或取消同步。', 'Wait for the sync, or cancel it.');
    return Object.values(f.dl).some(cwRunning) ? L('请等待下载完成，或取消下载。', 'Wait for the downloads, or cancel them.') : '';
  }
  return '';
}
const cwFirstBlocked = (f) => cwFlow(f).find((s) => s !== 'review' && cwBlock(f, s)) || null;
function cwOpenable(f) {
  const out = new Set();
  for (const s of cwFlow(f)) {
    if (CW_STEPS.indexOf(s) > f.reached) break;
    out.add(s);
    if (cwBlock(f, s)) break;
  }
  return out;
}
function cwGo(f, step) {
  if (step === f.step) return;
  f.dir = CW_STEPS.indexOf(step) > CW_STEPS.indexOf(f.step) ? 'next' : 'back';
  f.step = step;
  f.reached = Math.max(f.reached, CW_STEPS.indexOf(step));
  if (step === 'apps') cwAutoSync(f);
  renderView();
  const page = $('#view .page');
  if (page) page.scrollTop = 0;
  const title = $('#cw-title');
  if (title) title.focus({ preventScroll: true });
  f.dir = '';
}

/* ---- the downloads on the way ---- */
function cwGetQemu(f, p) {
  const t = installQemu(p.tag, p.rec, { via: f.exit });
  if (!t) return;
  f.qget = { tag: p.tag, task: t.id };
  t.listeners.push((ev) => { if (ev === 'done') { f.qemu = p.tag; renderView(); } });
  renderView();
}
function cwSync(f) {
  if (f.sync && cwRunning(f.sync)) return;
  const list = D().sources.slice();
  const t = quickTask(['同步全部来源', 'Sync app sources'], { type: 'source', id: '*' }, [`pvm app source sync --via ${f.exit}`],
    list.map((s) => [`同步 ${s.name}`, `Syncing ${s.name}`, 900, ['fetched index.json and index.json.sig', `signature ok (${s.fp})`, `${s.name}: ${Math.max(1, s.apps)} apps`]]), () => {
      list.forEach((s) => Object.assign(s, { err: '', synced: ['刚刚', 'just now'], apps: Math.max(1, s.apps) }));
      renderView();
    });
  f.sync = t.id;
  renderAll();
}
/* the official source is synced as the step opens, once, if it never was */
function cwAutoSync(f) {
  const official = D().sources.find((s) => s.builtin);
  if (!f.autoSynced && official && !official.synced) {
    f.autoSynced = true;
    cwSync(f);
  }
}
function cwGetPlugin(f, p) {
  const t = quickTask([`下载 ${p.name} 的插件`, `Install app plugin ${p.id}`], { type: 'plugin', id: p.id }, [`pvm app plugin install ${p.id} --via ${f.exit}`],
    [['下载并校验', 'Downloading and verifying', 1300, [`downloaded ${p.id} ${p.ver}`, 'sha256 ok', `installed plugin ${p.id}`]]], () => { p.installed = true; renderView(); });
  t.listeners.push((ev) => { if (ev === 'cancel' || ev === 'fail') { f.progs[p.id] = false; renderView(); } });
  f.dl[p.id] = t.id;
  renderAll();
}

/* ---- the request and its command ---- */
function cwRequest(f) {
  const d = D();
  return { name: f.name, image: f.image, user: f.user, cpus: f.cpus, mem: f.mem, disk: f.disk, exit: f.exit, qemu: f.qemu === d.defaultBuild ? 'default' : f.qemu,
    progs: Object.fromEntries(CATALOG.map((pid) => [pid, cwApps(f).includes(pid)])), set: cwSet(f), filledFrom: f.filledFrom };
}
function cwCli(f) {
  const r = cwRequest(f);
  return [`pvm create --name ${r.name} --image ${r.image} --user ${r.user} --cpus ${r.cpus} --mem ${r.mem * 1024} --disk ${r.disk}`,
    r.qemu !== 'default' ? `--qemu ${r.qemu}` : '', r.set.gpu === 'gl' ? '--virgl' : '', r.exit !== 'default' ? `--exit ${r.exit}` : '',
    ...setFlags(PVMSET(), r.set), ...cwApps(f).map((pid) => `--app ${pid}`)].filter(Boolean).join(' ');
}

/* ---- the steps ---- */
const cwChip = (text, kind = '') => `<span class="chip ${kind ? `chip--${kind}` : ''}">${text}</span>`;
function cwCard(name, value, chosen, icon, title, sub, marks = '', extra = '', dis = false) {
  return `<div class="cw-choice" data-chosen="${chosen}"><label class="cw-choice-main"><input type="radio" name="cw-${name}" value="${esc(value)}" data-c="cw-${name}" data-k="cw-${name}-${esc(value)}" ${chosen ? 'checked' : ''} ${dis ? 'disabled' : ''}>
    <span class="cw-choice-icon" aria-hidden="true">${ic(icon)}</span><span class="cw-choice-words"><span class="cw-choice-name"><span lang="en">${esc(title)}</span>${marks}</span><span class="cw-choice-sub">${sub}</span></span></label>${extra}</div>`;
}
function cwTestRow(f) {
  const t = f.check && f.check.via === f.exit ? cwTask(f.check.task) : null;
  const st = !t ? 'untested' : t.state === 'run' ? 'run' : t.state === 'done' ? 'ok' : t.state === 'cancelled' ? 'stopped' : 'fail';
  const text = { untested: L('尚未测试。线路通过连通性测试后才能继续。', 'Not tested yet. The route has to pass a test before you go on.'), run: L('正在测试连通性…', 'Testing reachability…'),
    ok: t ? cwSummary(t) : '', fail: L('无法连通。请修复这条线路，或换一条。', 'Not reachable. Fix the route, or pick another.'), stopped: L('测试已取消。', 'The test was cancelled.') }[st];
  const sign = st === 'run' ? '<span class="spinner" aria-hidden="true"></span>' : ic(st === 'ok' ? 'check' : st === 'fail' ? 'alert' : 'info');
  const acts = [
    st === 'untested' && btn(L('测试连通性', 'Test reachability'), 'cw-test', { cls: 'btn--sm btn--primary', icon: 'pulse', k: 'cw-test' }),
    st === 'run' && btn(L('取消', 'Cancel'), 'cw-stop', { id: t.id, cls: 'btn--sm', aria: L('取消测试', 'Cancel the test'), k: 'cw-test-stop' }),
    st === 'fail' && btn(L('重试', 'Retry'), 'cw-test', { cls: 'btn--sm btn--primary', icon: 'refresh', k: 'cw-test' }),
    (st === 'ok' || st === 'stopped') && btn(L('重新测试', 'Test again'), 'cw-test', { cls: 'btn--sm btn--ghost', icon: 'refresh', k: 'cw-test' }),
    st === 'fail' && btn(f.testOut ? L('隐藏输出', 'Hide output') : L('显示输出', 'Show output'), 'cw-test-out', { cls: 'btn--sm btn--ghost', k: 'cw-test-out' }),
  ].filter(Boolean).join('');
  const out = t && (st === 'run' || (st === 'fail' && f.testOut)) ? `<pre class="term cw-log" tabindex="0" lang="en">${(t.out || []).map((o) => esc(o.s)).join('\n') || ' '}</pre>` : '';
  return `<div class="cw-test" data-state="${st}"><div class="cw-test-line"><span class="cw-test-sign">${sign}</span><span class="cw-test-text" role="status">${text}</span><span class="row-gap">${acts}</span></div>
    ${st === 'fail' && t.err ? `<p class="cw-error" lang="en">${esc(P(t.err))}</p>` : ''}${out}</div>`;
}
function cwExit(f) {
  const d = D();
  const def = d.defaultExit;
  const mark = (n) => (n === def ? ` ${cwChip(L('默认', 'Default'), 'line')}` : '');
  const card = (value, icon, title, sub, marks = '') => cwCard('via', value, f.exit === value, icon, title, sub, marks, f.exit === value ? cwTestRow(f) : '');
  const kindIcon = (k) => (k === 'warp' ? 'cloud' : k === 'mihomo' ? 'route' : 'server');
  const group = (title, cards) => (cards.length ? `<section class="cw-group"><h3 class="cw-group-title">${title}</h3>${cards.join('')}</section>` : '');
  const groups = [
    group(L('默认线路', 'Default route'), def && def !== 'noexit' ? [card('default', 'star', L('跟随默认线路', 'Follow the default route'), L(`当前为 ${esc(exitLabel(def))}；默认线路改变时，虚拟机也随之改变。`, `Now ${esc(exitLabel(def))}; the VM changes along with the default.`))] : []),
    group(L('出口', 'Exits'), d.exits.map((e) => card(e.name, kindIcon(e.kind), e.name, `${kindLabel(e.kind)}${e.endpoint ? ` · ${esc(e.endpoint)}` : ''}`, mark(e.name)))),
    group(L('出口组', 'Exit groups'), d.exitGroups.map((g) => card(g.name, 'layers', g.name, `${g.members.map(esc).join(' → ')} · ${L(`当前使用 ${esc(groupActive(g) || g.members[0])}`, `now ${esc(groupActive(g) || g.members[0])}`)}`, mark(g.name)))),
    group(L('规则组', 'Rule groups'), d.ruleGroups.map((g) => card(g.name, 'rows', g.name, L(`${g.rules.length} 条规则`, `${g.rules.length} rule${g.rules.length === 1 ? '' : 's'}`), mark(g.name)))),
    group(L('不用出口', 'Without an exit'), [card('direct', 'globe', exitLabel('direct'), L('宿主机自己的网络和地址。', 'This computer’s own connection and address.'), mark('direct'))]),
  ].join('');
  const advice = !f.exit ? notice('info', 'info', L('推荐使用出口、出口组或分流组：下载和虚拟机的流量都不会经宿主机自己的网络出去。', 'An exit, an exit group or a split-rule group is recommended: the downloads and the VM then never go out through this computer’s own connection.'))
    : cwRoute(f) === 'direct' ? notice('warn', 'warning', L('直连会用宿主机自己的网络和地址完成下载，虚拟机也直接上网。如果不希望虚拟机被追溯到宿主机，请选择出口。', 'Direct uses this computer’s own connection and address, for the downloads and for the VM. Pick an exit when the VM should not be traced back to this computer.')) : '';
  const offer = d.exits.length >= 2 && !d.exitGroups.length ? `<div class="cw-offer"><span class="cw-offer-icon" aria-hidden="true">${ic('layers')}</span><div class="grow"><b>${L('把出口合成一个故障转移出口组', 'Combine your exits into a failover exit group')}</b><span class="hint">${L(`你有 ${d.exits.length} 个出口。出口组会使用第一个能连通的出口，某个出口断开时虚拟机仍能上网。`, `You have ${d.exits.length} exits. A group uses the first one that answers, so the VM stays online when one goes down.`)}</span></div>${btn(L('创建出口组…', 'Create an exit group…'), 'cw-group', { cls: 'btn--sm', icon: 'plus' })}</div>` : '';
  return `<p class="cw-lede">${L('QEMU、系统镜像和应用都经它下载，虚拟机从第一次开机起也走这条线路。', 'QEMU, the system image and the apps download through it, and the VM uses it from its first boot.')}</p>
    <div class="cw-groups">${groups}</div>${advice}${offer}<div class="row-gap">${btn(L('添加或导入出口…', 'Add or import an exit…'), 'cw-add-exit', { cls: 'btn--sm btn--ghost', icon: 'plus' })}</div>`;
}
function cwQemu(f) {
  const d = D();
  const whpx = d.accel === 'WHPX';
  const cards = d.builds.map((b) => {
    const c = CAPS[b.tag] || {};
    const marks = `${b.tag === d.defaultBuild ? ` ${cwChip(L('默认', 'Default'), 'line')}` : ''}${whpx && c.perf ? ' <span class="chip chip--perf" lang="en">PerfVM</span>' : ''}${c.virgl ? ` ${cwChip('virgl GPU', 'info')}` : ''}`;
    return cwCard('qemu', b.tag, f.qemu === b.tag, 'cpu', `QEMU ${b.tag}`, L(`项目构建 · ${b.size}`, `Project build · ${b.size}`), marks);
  }).join('');
  const missing = PINNED.filter((p) => !d.builds.some((b) => b.tag === p.tag));
  const get = f.qget ? cwTask(f.qget.task) : null;
  const more = missing.map((p) => {
    const mine = get && f.qget.tag === p.tag ? get : null;
    const st = mine ? mine.state : '';
    const action = st === 'run' ? btn(L('取消', 'Cancel'), 'cw-stop', { id: mine.id, cls: 'btn--sm', aria: L('取消下载', 'Cancel the download'), k: 'cw-qemu-stop' })
      : btn(st === 'fail' || st === 'cancelled' ? L('重试', 'Retry') : L('下载', 'Download'), 'cw-qemu-get', { id: p.tag, cls: `btn--sm ${p.rec ? 'btn--primary' : ''}`, icon: 'download', dis: !!(get && get.state === 'run') });
    return `<div class="cw-choice cw-choice--get"><div class="cw-choice-main"><span class="cw-choice-icon" aria-hidden="true">${ic('download')}</span><span class="cw-choice-words"><span class="cw-choice-name"><span lang="en">QEMU ${p.tag}</span>${p.rec ? ` ${cwChip(L('推荐', 'Recommended'), 'accent')}` : ''}</span><span class="cw-choice-sub">${p.rec ? L(`本版 pvm 推荐的构建 · ${p.mb} MB`, `The build this pvm recommends · ${p.mb} MB`) : L(`本版 pvm 固定的构建 · ${p.mb} MB`, `A build this pvm pins · ${p.mb} MB`)}</span></span><span class="row-gap">${action}</span></div>
      ${st === 'run' ? `<p class="hint cw-under">${L(`正在经 ${esc(exitLabel(cwRoute(f)))} 下载…`, `Downloading through ${esc(exitLabel(cwRoute(f)))}…`)}</p><div class="cw-under">${treeHtml(mine, 0)}</div>` : ''}
      ${st === 'cancelled' ? `<p class="hint cw-under">${L('下载已取消。', 'The download was cancelled.')}</p>` : ''}</div>`;
  }).join('');
  const slow = cwBuild(f) && !cwPerf(f) ? notice('info', 'info', whpx ? L('这个构建不会让虚拟机成为 PerfVM，运行会稍慢。后面会推荐减少动画，让应用保持流畅。', 'This build does not make the VM a PerfVM, so it runs a little slower. Reduced animations will be recommended for it, so that its apps stay responsive.')
    : L('宿主机上的 QEMU 没有硬件加速，虚拟机会很慢。后面会推荐减少动画，让应用保持流畅。', 'QEMU runs without hardware acceleration on this computer, so the VM is slow. Reduced animations will be recommended for it, so that its apps stay responsive.')) : '';
  return `<p class="cw-lede">${L('虚拟机运行所用的 QEMU 构建。在这里下载的构建也经你选的线路下载。', 'The QEMU build the VM runs on. A build downloaded here goes through the route you picked.')}</p>
    <div class="cw-list">${cards || `<p class="hint">${L('还没有 QEMU 构建：下载推荐的构建。', 'No QEMU build yet: download the recommended one.')}</p>`}</div>${slow}
    ${more ? `<h3 class="cw-group-title">${L('更多构建', 'More builds')}</h3><div class="cw-list">${more}</div>` : ''}`;
}
function cwImage(f) {
  const { rec, other } = cwImages();
  const list = f.imgTab === 'other' ? other : rec;
  const tab = (id, label, dis) => `<button type="button" aria-pressed="${f.imgTab === id}" data-a="cw-imgtab" data-id="${id}" ${dis ? 'disabled' : ''}>${label}</button>`;
  return `<p class="cw-lede">${L('推荐每个系统的最新版本，较旧的版本在“其他”里。', 'The newest version of each system is recommended; older ones are under Other.')}</p>
    <div class="seg" role="group" aria-label="${L('系统', 'Systems')}">${tab('rec', L('推荐', 'Recommended'))}${tab('other', L(`其他 · ${other.length}`, `Other · ${other.length}`), !other.length)}</div>
    <div class="cw-list">${list.map((i) => { const [text, kind] = cwImageState(i); return cwCard('image', i.spec, f.image === i.spec, 'drive', cwImageName(i.spec), `<code>${esc(i.spec)}</code>`, ` ${cwChip(text, kind)}${i.spec === D().defaultImage ? ` ${cwChip(L('默认', 'Default'), 'line')}` : ''}`); }).join('')}</div>`;
}
function cwSlider(f, key, label, min, max, step, unit) {
  return `<div class="field"><label for="cw-${key}">${label}</label><div class="slider-row"><input id="cw-${key}" type="range" min="${min}" max="${max}" step="${step}" value="${f[key]}" data-i="cw" data-key="${key}" aria-valuetext="${f[key]}${unit}"><output for="cw-${key}" id="cw-${key}-out">${f[key]}${unit}</output></div></div>`;
}
function cwNameField(f) {
  const ne = nameError(f.name);
  return `<div class="field"><label for="cw-name">${L('虚拟机名称', 'VM name')}</label><input id="cw-name" class="input input--mono" data-i="cw" data-key="name" value="${esc(f.name)}" autocomplete="off" spellcheck="false" aria-describedby="cw-name-err" aria-invalid="${!!ne}"><span class="err" id="cw-name-err">${esc(ne)}</span></div>`;
}
function cwBasics(f) {
  const ue = cwUserError(f.user);
  return `<div class="form-grid">${cwNameField(f)}
      <div class="field"><label for="cw-user">${L('Guest 用户名', 'Guest user name')}</label><input id="cw-user" class="input input--mono" data-i="cw" data-key="user" value="${esc(f.user)}" autocomplete="off" spellcheck="false" aria-describedby="cw-user-h cw-user-err" aria-invalid="${!!ue}"><span class="err" id="cw-user-err">${esc(ue)}</span><span class="hint" id="cw-user-h">${L('虚拟机里的账户。在你修改之前，它会跟随虚拟机名称。', 'The account in the VM. It follows the VM’s name until you change it.')}</span></div></div>
    <div class="block"><div class="block-head"><h3>${L('资源', 'Resources')}</h3><span class="hint">${L('这台电脑有 12 个逻辑处理器、32 GB 内存。', 'This host has 12 logical processors and 32 GB of memory.')}</span></div>
      <div class="form-stack">${cwSlider(f, 'cpus', 'CPU', 1, 12, 1, '')}${cwSlider(f, 'mem', L('内存', 'Memory'), 1, 30, 1, ' GB')}<p class="hint" style="margin:-6px 0 0">${L('最多 30 GB，给宿主机自己留下 2 GB。', 'Up to 30 GB, so that this computer keeps 2 GB for itself.')}</p>${cwSlider(f, 'disk', L('磁盘', 'Disk'), 10, 512, 1, ' GB')}</div></div>`;
}
function cwAppsStep(f) {
  const official = D().sources.find((s) => s.builtin);
  const sync = f.sync ? cwTask(f.sync) : null;
  const syncing = sync && sync.state === 'run';
  const line = syncing ? L(`正在经 ${esc(exitLabel(cwRoute(f)))} 同步来源…`, `Syncing the sources through ${esc(exitLabel(cwRoute(f)))}…`)
    : sync && sync.state === 'cancelled' ? L('同步已取消。', 'The sync was cancelled.')
      : official && official.synced ? L(`来源同步于 ${esc(P(official.synced))}`, `Sources synced ${esc(P(official.synced))}`) : L('来源尚未同步。', 'The sources have not been synced yet.');
  const bar = `<div class="cw-sync">${syncing ? '<span class="spinner" aria-hidden="true"></span>' : ic('refresh')}<span class="hint" role="status">${line}</span>${syncing ? btn(L('取消', 'Cancel'), 'cw-stop', { id: sync.id, cls: 'btn--sm', aria: L('取消同步', 'Cancel the sync'), k: 'cw-sync-stop' }) : btn(L('同步来源', 'Sync sources'), 'cw-sync', { cls: 'btn--sm', icon: 'refresh' })}</div>`;
  const shown = D().plugins.filter((p) => !CW_BUILTIN.includes(p.id) && CATALOG.includes(p.id)).sort((a, b) => Number(b.window) - Number(a.window) || a.name.localeCompare(b.name));
  const cards = shown.map((p) => {
    const t = f.dl[p.id] ? cwTask(f.dl[p.id]) : null;
    const st = t ? t.state : '';
    const fits = cwFits(f, p.id);
    const status = !fits ? cwChip(L(`不适用于 ${cwImageName(f.image)}`, `Not for ${cwImageName(f.image)}`), 'warn') : p.installed ? cwChip(L('已在本机', 'On this computer'), 'ok') : cwChip(L('选中后下载', 'Downloads when picked'), 'info');
    const under = st === 'run' ? `<div class="cw-get"><span class="spinner" aria-hidden="true"></span><span class="hint">${L(`正在经 ${esc(exitLabel(cwRoute(f)))} 下载…`, `Downloading through ${esc(exitLabel(cwRoute(f)))}…`)}</span>${btn(L('取消', 'Cancel'), 'cw-stop', { id: t.id, cls: 'btn--sm', aria: L('取消下载', 'Cancel the download'), k: `cw-app-stop-${p.id}` })}</div>`
      : st === 'cancelled' ? `<div class="cw-get"><span class="hint">${L('下载已取消。', 'The download was cancelled.')}</span></div>` : '';
    return `<div class="cw-app"><label class="pick"><input type="checkbox" data-c="cw-app" data-key="${p.id}" data-k="cw-app-${p.id}" ${f.progs[p.id] && fits ? 'checked' : ''} ${fits ? '' : 'disabled'}>
      <span class="pick-head">${appIcon(p.id, 'appicon--xs')}<b lang="en">${esc(p.name)}</b>${cwChip(p.window ? L('窗口', 'Window') : L('终端', 'Terminal'), 'line')}</span>
      <span class="pick-desc">${esc(P(p.desc))}</span><span class="pick-meta">${p.ver !== 'builtin' ? `<span lang="en">v${esc(p.ver)}</span>` : ''}<span>${originName(p.origin)}</span>${status}</span></label>${under}</div>`;
  }).join('');
  return `<p class="cw-lede">${L('选中的应用会在创建时安装。宿主机上还没有的插件现在就会下载，经你选的线路。', 'The apps picked are installed as the VM is created. A plugin that is not on this computer yet downloads now, through the route you picked.')}</p>
    ${bar}<div class="pick-grid">${cards}</div><p class="hint">${L('每台虚拟机都自带 Firefox，用于网页和桌面应用打开的链接。', 'Firefox comes with every VM, for web pages and the links desktop apps open.')}</p>`;
}
const CW_PRESETS = [
  ['desktop', 'monitor', ['日常桌面', 'Everyday desktop'], ['适合日常交互，与宿主机紧密协作：双向剪贴板、拖放文件、通知、声音，登录状态和通行密钥由宿主机保管。', 'For daily interactive use, closely tied to this computer: clipboard both ways, dropped files, notifications, sound, and sign-ins and passkeys kept by this computer.']],
  ['pvm', 'shield', ['PVM 默认', 'PVM default'], ['均衡：通知和声音开启，剪贴板和拖放文件关闭；所选应用建议时，密钥环由宿主机保管。', 'Balanced: notifications and sound on, clipboard and dropped files off. The keyring is kept by this computer when an app you picked recommends it.']],
  ['strict', 'lock', ['严格隔离', 'Strict isolation'], ['虚拟机与宿主机之间只留最少的通道，适合不受信任的代码：全部关闭。', 'The least that passes between the VM and this computer, for code you do not trust: everything off.']],
  ['custom', 'sliders', ['自定义', 'Custom'], ['逐项设置功能性和安全性。', 'Set functionality and security one option at a time.']],
];
const cwSaid = (k, v) => { const o = SETTINGS[k].opts.find(([x]) => String(x) === String(v)); return `${P(SETTINGS[k].label)}${L('：', ': ')}${o ? L(o[1], o[2]) : esc(v)}`; };
const cwChips = (s) => `<span class="cw-chips">${CW_KEYS.map((k) => `<span class="cw-chip">${cwSaid(k, s[k])}</span>`).join('')}</span>`;
function cwPresets(f) {
  const recs = cwRecs(f);
  const cards = CW_PRESETS.map(([m, icn, name, text]) => `<button type="button" class="preset" aria-pressed="${f.mode === m}" data-a="cw-preset" data-id="${m}"><span class="preset-icon" aria-hidden="true">${ic(icn)}</span><span class="preset-words"><span class="preset-name">${P(name)}${m === 'pvm' ? cwChip(L('推荐', 'Recommended'), 'accent') : ''}<span class="preset-check">${ic('check')}</span></span><span class="preset-text">${P(text)}</span>${m === 'custom' ? '' : cwChips(cwPreset(f, m))}</span></button>`).join('');
  return `<p class="cw-lede">${L('虚拟机窗口与宿主机之间的协作方式。选预设会直接进入确认；选“自定义”会在接下来两步里逐项设置。', 'How the VM’s windows work with this computer. A preset goes straight to the review; Custom sets each option in the next two steps.')}</p>
    ${recs.length ? notice('info', 'info', `${recLead(recs)}${recList(recs)}`) : ''}<div class="guide-presets cw-presets" role="group" aria-label="${L('应用设置', 'App settings')}">${cards}</div>`;
}
/* cwFeature is one setting of Custom: what it does, and each choice with what
   it means; the one recommended is marked, by the plugins of the apps picked
   where they say */
function cwFeature(f, key, icn, title, text, value, options, best, note = '', change = 'cw-set') {
  const rec = cwRecs(f).find((r) => r.k === key);
  const want = rec ? rec.v : best;
  const badge = rec ? cwChip(L(`推荐（${esc(rec.apps.join('、'))}）`, `Recommended for ${esc(rec.apps.join(', '))}`), 'accent') : cwChip(L('推荐', 'Recommended'), 'accent');
  return `<section class="feature" role="radiogroup" aria-labelledby="cw-f-${key}" aria-describedby="cw-f-${key}-t"><div class="feature-head"><span class="feature-icon" aria-hidden="true">${ic(icn)}</span><div><h4 class="feature-title" id="cw-f-${key}">${title}</h4><p class="hint" id="cw-f-${key}-t">${text}</p></div></div>
    <div class="feature-options" data-count="${options.length}">${options.map(([v, name, hint, dis]) => `<label class="radio-card feature-option"><input type="radio" name="cw-f-${key}" value="${v}" data-c="${change}" data-key="${key}" data-k="cw-f-${key}-${v}" ${String(value) === String(v) ? 'checked' : ''} ${dis ? 'disabled' : ''}><span><span class="feature-option-name">${name}${String(want) === String(v) ? badge : ''}</span><span class="hint">${hint}</span></span></label>`).join('')}</div>${note}</section>`;
}
function cwFunction(f) {
  const s = cwSet(f);
  const perf = cwPerf(f);
  const off = L('关闭', 'Off');
  return `<p class="cw-lede">${L('虚拟机里的应用能在宿主机上做什么。', 'What the VM’s apps can do on this computer.')}</p><div class="guide-features">
    ${cwFeature(f, 'notifications', 'bell', L('应用通知', 'Notifications'), L('虚拟机里应用发出的通知是否显示在宿主机上。', 'Whether the notifications of apps in the VM show on this computer.'), s.notifications, [['on', L('开启', 'On'), L('显示在宿主机的通知中心，标题前加上虚拟机名；链接和按钮会被去掉。', 'They show in this computer’s notification center, each title starting with the VM’s name; links and buttons are left out.')], ['off', off, L('通知留在虚拟机里。', 'Notifications stay in the VM.')]], 'on')}
    ${cwFeature(f, 'audio', 'volume', L('声音播放', 'Sound playback'), L('虚拟机的声音是否在宿主机上播放。', 'Whether the VM’s sound plays on this computer.'), s.audio === 'off' ? 'off' : 'out', [['out', L('在本机播放', 'Play here'), L('虚拟机的声音从宿主机的扬声器播放。', 'The VM’s sound plays on this computer’s speakers.')], ['off', off, L('虚拟机完全静音。', 'The VM is silent.')]], 'out', '', 'cw-play')}
    ${cwFeature(f, 'motion', 'sparkle', L('动画效果', 'Animations'), perf ? L('虚拟机里的程序是否使用动画。', 'Whether programs in the VM animate.') : L('虚拟机里的程序是否使用动画。在这个构建上，减少动画能让程序保持流畅。', 'Whether programs in the VM animate. On this build, fewer animations keep them responsive.'), s.motion, [
      ['default', L('默认', 'Default'), L('兼容 CPU 上减少动画，PerfVM 上跟随宿主机的设置。', 'Reduced on the compatible CPU, as this computer says on a PerfVM.')],
      ['system', L('跟随宿主机', 'Follow the host'), L('跟随宿主机自己的动画设置。', 'As this computer’s own animation setting says.')],
      ['reduce', L('减少', 'Reduce'), L('不用滑动和缩放效果：在较慢的虚拟机里程序更跟手。', 'No sliding or zooming: programs feel quicker in a slower VM.')],
      ['full', L('完整', 'Full'), L('保留全部动画，即使虚拟机较慢。', 'Every animation, even in a slower VM.')]], perf ? 'default' : 'reduce')}
    ${cwFeature(f, 'gpu', 'cpu', L('GPU 绘制', 'GPU drawing'), L('Chromium 和 Electron 程序（如 Claude Desktop）如何绘制窗口。', 'How Chromium and Electron programs, such as Claude Desktop, draw their windows.'), s.gpu, [
      ['off', L('软件绘制', 'In software'), L('窗口以更高的帧率传到宿主机。所有构建都可用。', 'Their windows reach this computer at more frames a second. Works on every build.')],
      ['gl', L('用虚拟机的 GPU', 'On the VM’s GPU'), cwVirgl(f) ? L('占用的 CPU 更少，但滚动和动画不如软件绘制流畅，虚拟机也没有 RAM 快照。', 'Less CPU, but scrolling and animations are less smooth, and the VM has no RAM snapshots.') : L('需要带 virgl GPU 的 QEMU 构建，所选构建没有。', 'Needs a QEMU build with the virgl GPU, which the build picked does not have.'), !cwVirgl(f)]], 'off')}
  </div>`;
}
function cwSecurity(f) {
  const s = cwSet(f);
  const off = L('关闭', 'Off');
  const quiet = s.audio === 'off';
  const micNote = quiet ? `<p class="hint">${L('声音播放已关闭，麦克风也保持关闭。', 'Sound playback is off, so the microphone stays off too.')}</p>` : s.audio === 'both' ? notice('warn', 'warning', L('宿主机的麦克风将对虚拟机里的程序可见。', 'This computer’s microphone will be open to the programs in the VM.')) : '';
  return `<p class="cw-lede">${L('虚拟机与宿主机之间可以传递什么。', 'What may pass between the VM and this computer.')}</p><div class="guide-features">
    ${cwFeature(f, 'clipboard', 'copy', L('剪贴板', 'Clipboard'), L('宿主机和虚拟机窗口之间，复制的内容可以往哪边粘贴。', 'Which way copied text may travel between this computer and the VM’s windows.'), s.clipboard, [
      ['off', off, L('两边互不相通，敏感内容不会经剪贴板泄漏。', 'Nothing crosses, so nothing sensitive leaks through the clipboard.')],
      ['to-guest', L('宿主机到虚拟机', 'Host to VM'), L('在宿主机复制，到虚拟机里粘贴。', 'Copy here, paste in the VM.')],
      ['to-host', L('虚拟机到宿主机', 'VM to host'), L('在虚拟机里复制，到宿主机粘贴。', 'Copy in the VM, paste here.')],
      ['both', L('双向', 'Both ways'), L('两边可以互相复制粘贴。', 'Copy and paste freely between the two.')]], 'off')}
    ${cwFeature(f, 'drop', 'upload', L('拖放文件与文件夹', 'Drop files and folders'), L('把宿主机上的文件或文件夹拖到虚拟机的应用窗口上，会传进虚拟机的 ~/Downloads。', 'Files or folders dropped from this computer on one of the VM’s windows are uploaded to ~/Downloads in the VM.'), s.drop, [['off', off, L('不能拖入文件。', 'Files cannot be dropped in.')], ['on', L('开启', 'On'), L('可以拖入一个或多个文件和文件夹。', 'One or more files and folders can be dropped in.')]], 'off')}
    ${cwFeature(f, 'mic', 'pulse', L('麦克风输入权限', 'Microphone'), L('虚拟机里的程序能否听到宿主机的麦克风。', 'Whether programs in the VM can hear this computer’s microphone.'), s.audio === 'both' ? 'on' : 'off', [['off', off, L('麦克风对虚拟机保持关闭。', 'The microphone stays closed to the VM.'), quiet], ['on', L('开启', 'On'), L('虚拟机里的程序能听到宿主机的麦克风。仅用于语音输入或通话。', 'Programs in the VM hear this computer’s microphone. Only for voice input or calls.'), quiet]], 'off', micNote, 'cw-mic')}
    ${cwFeature(f, 'keyring', 'key', L('登录密钥环', 'Sign-in keyring'), L('虚拟机里的图形应用把登录凭证存在密钥环里。这里决定密钥环的密码由谁保管。', 'Graphical apps in the VM keep their sign-ins in the VM’s keyring. This decides who holds its password.'), s.keyring, [['off', L('交给虚拟机', 'Left to the VM'), L('应用可能要你输入密钥环密码，或在虚拟机重启后重新登录。', 'Apps may ask for the keyring’s password, or sign in again after the VM restarts.')], ['host', L('密码保存在本机', 'Password kept on this computer'), L('pvm 在应用启动前自动解锁，重启后应用仍保持登录。', 'pvm unlocks it before apps start, so apps stay signed in after a restart.')]], cwKeyring(f) ? 'host' : 'off')}
    ${cwFeature(f, 'passkeys', 'fingerprint', L('通行密钥', 'Passkeys'), L('虚拟机里的浏览器和应用可以用通行密钥注册和登录网站，密钥由宿主机为这台虚拟机单独保管。', 'Browsers and apps in the VM can sign up and sign in with passkeys, kept by this computer for this VM alone.'), s.passkeys, [['off', off, L('网站只能用密码或其他方式登录。', 'Sites fall back to passwords or other ways to sign in.')], ['host', L('保存在本机，每次使用时验证', 'Kept on this computer, verified on each use'), L('每次注册或登录都先在宿主机上核验。', 'Each sign-up or sign-in asks on this computer first.')]], 'off')}
  </div>`;
}
function cwSheet(f) {
  const d = D();
  const r = cwRequest(f);
  const t = f.check ? cwTask(f.check.task) : null;
  const img = d.images.find((i) => i.spec === f.image);
  const [imgText, imgKind] = img ? cwImageState(img) : ['', ''];
  const row = (step, label, value) => `<div class="cw-row"><dt>${label}</dt><dd>${value}</dd><dd class="cw-edit">${btn(L('修改', 'Change'), 'cw-go', { id: step, cls: 'btn--sm btn--ghost', aria: L(`修改${label}`, `Change ${label}`) })}</dd></div>`;
  const via = f.exit === 'default' ? L(`跟随默认（${esc(exitLabel(d.defaultExit))}）`, `Default (${esc(exitLabel(d.defaultExit))})`) : esc(exitLabel(f.exit));
  const apps = cwApps(f);
  return `<dl class="cw-review">
    ${row('exit', P(CW_NAMES.exit), `<span lang="en">${via}</span>${cwPassed(f) && t ? ` <span class="chip chip--ok">${ic('check')}${cwSummary(t)}</span>` : ''}`)}
    ${row('qemu', P(CW_NAMES.qemu), `QEMU ${esc(f.qemu)}${f.qemu === d.defaultBuild ? `<span class="hint"> · ${L('默认构建', 'the default build')}</span>` : ''}${d.accel === 'WHPX' && cwPerf(f) ? ' <span class="chip chip--perf" lang="en">PerfVM</span>' : ''}${r.set.gpu === 'gl' ? ` ${cwChip('virgl GPU', 'info')}` : ''}`)}
    ${row('image', P(CW_NAMES.image), `${cwImageName(f.image)} <code>${esc(f.image)}</code> ${cwChip(imgText, imgKind)}`)}
    ${row('basics', P(CW_NAMES.basics), `${L('Guest 用户', 'Guest user')} <code>${esc(f.user || '-')}</code><br>${L(`${f.cpus} 个 vCPU · ${f.mem} GB 内存 · ${f.disk} GB 磁盘`, `${f.cpus} vCPU${f.cpus === 1 ? '' : 's'} · ${f.mem} GB memory · ${f.disk} GB disk`)}`)}
    ${row('apps', P(CW_NAMES.apps), `${apps.length ? `<span lang="en">${apps.map((pid) => esc(prog(pid).name)).join(', ')}</span>` : L('无', 'None')}<span class="hint"> · ${L('另含 Firefox', 'with Firefox')}</span>`)}
    ${row('preset', P(CW_NAMES.preset), `<b>${P(CW_PRESETS.find(([m]) => m === f.mode)[2])}</b>${cwChips(r.set)}`)}
  </dl>`;
}
function cwReview(f) {
  const unmet = cwRecs(f).filter((x) => String(cwSet(f)[x.k]) !== String(x.v) && (x.k !== 'gpu' || cwVirgl(f)));
  return `<div class="cw-name">${cwNameField(f)}<p class="hint" id="cw-user-note">${f.userTouched ? L(`Guest 用户名保持为 ${esc(f.user)}。`, `The guest user name stays ${esc(f.user)}.`) : L('Guest 用户名会跟随它。', 'The guest user name follows it.')}</p></div>
    <div id="cwSheet">${cwSheet(f)}</div>
    ${unmet.length ? notice('info', 'info', `${recLead(unmet)}${recList(unmet)}`, btn(L('采用建议的设置', 'Apply recommended settings'), 'cw-rec', { cls: 'btn--sm' })) : ''}
    <details class="fold flat" data-fold="cwCli"><summary>${ic('chev', 'chev')}${L('显示 CLI 命令', 'Show the CLI command')}<span class="hint">${L('等效的 pvm create 命令', 'The same create, as pvm create')}</span></summary>
      <div class="fold-body" style="padding:10px 0 0;border:0"><div class="cmdline"><code id="cw-cli">${esc(cwCli(f))}</code></div></div></details>`;
}
const CW_BODY = { exit: cwExit, qemu: cwQemu, image: cwImage, basics: cwBasics, apps: cwAppsStep, preset: cwPresets, function: cwFunction, security: cwSecurity, review: cwReview };

function cwFoot(f) {
  const flow = cwFlow(f);
  const i = flow.indexOf(f.step);
  const last = f.step === 'review';
  const stuck = last ? cwFirstBlocked(f) : null;
  const why = last ? (stuck ? L(`请先检查“${P(CW_NAMES[stuck])}”这一步。`, `Check the step ${P(CW_NAMES[stuck])} first.`) : '') : cwBlock(f, f.step);
  const ok = !nameError(f.name);
  return `${i > 0 ? btn(L('上一步', 'Previous'), 'cw-prev', { icon: 'arrowLeft' }) : '<span></span>'}<span class="cw-why" role="status">${why}</span>
    ${last && stuck ? btn(L(`前往“${P(CW_NAMES[stuck])}”`, `Go to ${P(CW_NAMES[stuck])}`), 'cw-go', { id: stuck, cls: 'btn--ghost' }) : ''}
    ${last ? btn(L(`创建 ${ok ? esc(f.name) : '虚拟机'}`, `Create ${ok ? esc(f.name) : 'the VM'}`), 'cw-create', { cls: 'btn--primary', icon: 'plus', dis: !!why, k: 'cw-create' })
    : btn(L('下一步', 'Next'), 'cw-next', { cls: 'btn--primary', icon: 'chev', dis: !!why, k: 'cw-next' })}`;
}
function cwStepper(f) {
  const flow = cwFlow(f);
  const here = CW_STEPS.indexOf(f.step);
  const open = cwOpenable(f);
  return `<nav class="cw-steps" aria-label="${L('创建虚拟机的步骤', 'Steps of creating a VM')}"><ol>${CW_STEPS.map((s, i) => {
    const skipped = !flow.includes(s);
    const state = s === f.step ? 'current' : skipped ? 'skipped' : i < here ? 'done' : 'todo';
    return `<li class="cw-step" data-state="${state}"><button type="button" data-a="cw-go" data-id="${s}" ${s !== f.step && !open.has(s) ? 'disabled' : ''} ${s === f.step ? 'aria-current="step"' : ''}>
      <span class="cw-step-num" aria-hidden="true">${state === 'done' ? ic('check') : skipped ? '–' : flow.indexOf(s) + 1}</span><span class="cw-step-name">${P(CW_NAMES[s])}</span>${skipped ? `<span class="sr-only">${L('（仅自定义时使用）', ' (only for Custom)')}</span>` : ''}</button></li>`;
  }).join('')}</ol></nav>`;
}
/* cwView is the wizard; a group or an exit added from its first step is picked */
function cwView(f) {
  const d = D();
  if (S.ui.cwSeen) {
    const now = [...d.exits.map((e) => e.name), ...d.exitGroups.map((g) => g.name)];
    const added = now.find((n) => !S.ui.cwSeen.includes(n));
    if (added) { f.exit = added; f.check = null; S.ui.cwSeen = null; }
  }
  const notes = [
    f.filledFrom ? notice('info', 'info', L(`已按刚删除的 <b>${esc(f.filledFrom)}</b> 的设置填好。核对后再创建。`, `Filled in with the settings of <b>${esc(f.filledFrom)}</b>, which was deleted. Check them, then create it again.`)) : '',
  ].filter(Boolean).join('');
  return `<div class="cw">${notes}${cwStepper(f)}
    <section class="cw-panel" ${f.dir ? `data-dir="${f.dir}"` : ''} aria-labelledby="cw-title"><h2 class="cw-title" id="cw-title" tabindex="-1">${P(CW_TITLES[f.step])}</h2>${CW_BODY[f.step](f)}</section>
    <div class="cw-foot" id="cwFoot">${cwFoot(f)}</div></div>`;
}
/* cwPatch follows what is typed without drawing the step again */
function cwPatch(f) {
  const ne = nameError(f.name);
  const e = $('#cw-name-err');
  if (e) e.textContent = ne;
  const n = $('#cw-name');
  if (n) n.setAttribute('aria-invalid', String(!!ne));
  const u = $('#cw-user');
  if (u && document.activeElement !== u) u.value = f.user;
  const ue = $('#cw-user-err');
  if (ue) ue.textContent = cwUserError(f.user);
  const sheet = $('#cwSheet');
  if (sheet) sheet.innerHTML = cwSheet(f);
  const cli = $('#cw-cli');
  if (cli) cli.textContent = cwCli(f);
  const foot = $('#cwFoot');
  if (foot) foot.innerHTML = cwFoot(f);
}

const cwF = () => S.ui.createForm;
Object.assign(ACT, {
  'group-test': (el) => groupTest(el.dataset.id),
  'cw-go': (el) => cwGo(cwF(), el.dataset.id),
  'cw-next': () => { const f = cwF(); const flow = cwFlow(f); const i = flow.indexOf(f.step); if (!cwBlock(f, f.step) && i < flow.length - 1) cwGo(f, flow[i + 1]); },
  'cw-prev': () => { const f = cwF(); const flow = cwFlow(f); const i = flow.indexOf(f.step); if (i > 0) cwGo(f, flow[i - 1]); },
  'cw-test': () => cwTest(cwF()),
  'cw-stop': (el) => { cwStop(el.dataset.id); renderView(); },
  'cw-test-out': () => { const f = cwF(); f.testOut = !f.testOut; renderView(); },
  'cw-add-exit': () => { S.ui.cwSeen = [...D().exits.map((e) => e.name), ...D().exitGroups.map((g) => g.name)]; openDlg('addExit'); },
  'cw-group': () => { S.ui.cwSeen = [...D().exits.map((e) => e.name), ...D().exitGroups.map((g) => g.name)]; openDlg('group'); },
  'cw-qemu-get': (el) => { const p = PINNED.find((x) => x.tag === el.dataset.id); if (p) cwGetQemu(cwF(), p); },
  'cw-imgtab': (el) => { cwF().imgTab = el.dataset.id; renderView(); },
  'cw-sync': () => cwSync(cwF()),
  'cw-preset': (el) => {
    const f = cwF();
    const m = el.dataset.id;
    if (m === 'custom' && !f.own) f.own = cwSet(f);
    f.mode = m;
    cwGo(f, m === 'custom' ? 'function' : 'review');
  },
  'cw-rec': () => {
    const f = cwF();
    const s = { ...cwSet(f) };
    cwRecs(f).forEach((x) => { if (x.k !== 'gpu' || cwVirgl(f)) s[x.k] = x.v; });
    Object.assign(f, { own: s, mode: 'custom' });
    renderView();
  },
  'cw-create': () => {
    const f = cwF();
    const stuck = cwFirstBlocked(f);
    if (stuck) { cwGo(f, stuck); return; }
    createVm(cwRequest(f));
  },
});
Object.assign(CHG, {
  'cw-via': (el, v) => {
    const f = cwF();
    if (!el.checked || f.exit === v) return;
    if (f.check) cwStop(f.check.task);
    Object.assign(f, { exit: v, check: null, testOut: false });
    renderView();
  },
  'cw-qemu': (el, v) => { if (el.checked) { cwF().qemu = v; renderView(); } },
  'cw-image': (el, v) => { if (el.checked) { cwF().image = v; renderView(); } },
  'cw-app': (el, v) => {
    const f = cwF();
    const p = getPlugin(el.dataset.key);
    f.progs[p.id] = v;
    if (v && !p.installed && !cwRunning(f.dl[p.id])) cwGetPlugin(f, p);
    if (!v) cwStop(f.dl[p.id]);
    renderView();
  },
  'cw-set': (el, v) => { if (!el.checked) return; const f = cwF(); f.own = { ...cwSet(f), [el.dataset.key]: v }; renderView(); },
  'cw-play': (el, v) => { if (!el.checked) return; const f = cwF(); const s = cwSet(f); f.own = { ...s, audio: v === 'off' ? 'off' : s.audio === 'both' ? 'both' : 'out' }; renderView(); },
  'cw-mic': (el, v) => { if (!el.checked) return; const f = cwF(); f.own = { ...cwSet(f), audio: v === 'on' ? 'both' : 'out' }; renderView(); },
});
document.addEventListener('input', (e) => {
  const el = e.target;
  if (!el.dataset || el.dataset.i !== 'cw') return;
  const f = cwF();
  const key = el.dataset.key;
  if (el.type === 'range') {
    f[key] = Number(el.value);
    const unit = key === 'cpus' ? '' : ' GB';
    const o = $(`#cw-${key}-out`);
    if (o) o.textContent = `${f[key]}${unit}`;
    el.setAttribute('aria-valuetext', `${f[key]}${unit}`);
  } else {
    f[key] = el.value.trim();
    if (key === 'name' && !f.userTouched) f.user = f.name.toLowerCase();
    if (key === 'user') f.userTouched = true;
  }
  cwPatch(f);
});
