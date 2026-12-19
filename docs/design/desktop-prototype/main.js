/* ===== glue: helpers, actions, events, startup ===== */
function store(k, v) { try { window.localStorage.setItem(`pvm-proto-${k}`, v); } catch (e) { /* private mode */ } }
function load(k) { try { return window.localStorage.getItem(`pvm-proto-${k}`); } catch (e) { return null; } }
function announce(text) {
  const live = $('#live');
  live.textContent = '';
  window.setTimeout(() => { live.textContent = text; }, 40);
}
function toast(text, o = {}) {
  if (S.ui.winHidden) { deskNote(text); return; }
  const box = $('#toasts');
  const el = document.createElement('div');
  el.className = 'toast';
  el.innerHTML = `${ic(o.icon || 'check')}<span>${esc(text)}</span>`;
  box.appendChild(el);
  while (box.children.length > 3) box.firstChild.remove();
  announce(text);
  window.setTimeout(() => el.remove(), o.ms || 3600);
}
function copyText(text, okMsg) {
  const fail = () => toast(L('这个预览里不能写剪贴板。', 'This preview can’t write to the clipboard.'), { icon: 'info' });
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(() => toast(okMsg || L('已复制', 'Copied'), { icon: 'copy' }), fail);
      return;
    }
  } catch (e) { /* fall through */ }
  fail();
}
const paintIn = (sel, html) => { const box = $(sel); if (box) paint(box, html); };
function focusMain() {
  if (S.ui.winHidden) return;
  const m = $('#main');
  m.scrollTop = 0;
  m.focus({ preventScroll: true });
}
function staticLabels() {
  $('#side').setAttribute('aria-label', L('主导航', 'Main navigation'));
  $('#taskbar').setAttribute('aria-label', L('任务栏（模拟）', 'Taskbar (simulated)'));
  $('#lcards').setAttribute('aria-label', L('启动卡片', 'Launch cards'));
}

/* ===== window, launcher, drawer ===== */
function showWin() {
  if (!S.ui.winHidden) return;
  S.ui.winHidden = false;
  $('#win').hidden = false;
  raise($('#win'));
  renderTaskbar();
}
function hideWin() {
  S.ui.winHidden = true;
  S.ui.launcher = false;
  closeMenus();
  $('#win').hidden = true;
  renderLauncher();
  renderTitlebar();
  renderTaskbar();
  const b = $('#taskbar [data-a="tbar-pvm"]');
  if (b) b.focus();
}
function toggleLauncher(open = !S.ui.launcher, refocus = true) {
  S.ui.launcher = open;
  if (open) { S.ui.launchQ = ''; closeMenus(); showWin(); }
  renderLauncher();
  renderTitlebar();
  if (open) { const q = $('#launchQ'); if (q) q.focus(); } else if (refocus) { const b = $('#titlebar [data-a="launcher"]'); if (b) b.focus(); }
}
function toggleDrawer(open = !S.ui.drawer) {
  S.ui.drawer = open;
  renderChrome();
  if (open) { const c = $('#drawer [data-k="drawer-close"]'); if (c) c.focus(); } else { const b = $('#titlebar [data-a="drawer"]'); if (b) b.focus(); }
}
function toggleStart(open = !S.ui.start, refocus = false) {
  S.ui.start = open;
  renderStart();
  renderTaskbar();
  if (open) { const f = $('#startMenu .desk-icon'); if (f) f.focus(); } else if (refocus) { const b = $('#taskbar [data-a="start-menu"]'); if (b) b.focus(); }
}
let mainZ = 10;
function raise(el) {
  if (!el) return;
  if (S.z > 600) {
    /* keep every window below the taskbar and the launch cards */
    const all = [{ z: mainZ, set: (z) => { mainZ = z; $('#win').style.zIndex = z; } }].concat(S.appWins.map((w) => ({ z: w.z, set: (z) => { w.z = z; const n = $(`#aw-${w.id}`); if (n) n.style.zIndex = z; } })));
    all.sort((a, b) => a.z - b.z).forEach((x, i) => x.set(30 + i));
    S.z = 30 + all.length;
  }
  if (el.id === 'win') { mainZ = ++S.z; el.style.zIndex = mainZ; return; }
  const w = S.appWins.find((x) => `aw-${x.id}` === el.id);
  if (w) { w.z = ++S.z; el.style.zIndex = w.z; }
}
function showTask(id) {
  showWin();
  S.ui.drawer = true;
  S.ui.openTask = id;
  renderChrome();
  const el = $(`#task-${id}`);
  if (el) { el.scrollIntoView({ block: 'nearest' }); const h = el.querySelector('.task-head'); if (h) h.focus(); }
}
function goView(id) {
  S.ui.launcher = false;
  showWin();
  if (id === 'create' && S.ui.create) {
    const t = D().tasks.find((x) => x.id === S.ui.create.task);
    if (!t || t.state === 'done') { S.ui.create = null; S.ui.createForm = null; }
  }
  S.ui.view = id;
  if (id !== 'vm') S.ui.vm = null;
  S.ui.setDraft = null;
  S.ui.portForm = null;
  renderAll();
  $('#main').scrollTop = 0;
}
function openVm(vmn, tab = 'overview') {
  if (!getVm(vmn)) return;
  S.ui.launcher = false;
  showWin();
  S.ui.view = 'vm';
  S.ui.vm = vmn;
  S.ui.vmTab = tab;
  S.ui.setDraft = null;
  S.ui.portForm = null;
  renderAll();
  focusMain();
}

/* ===== VMs ===== */
function whenRunning(v, then, what) {
  if (v.state === 'running' || v.state === 'failed') { then(); return; }
  const go = () => {
    const t = startVm(v);
    t.listeners.push((ev) => {
      if (ev === 'done') then();
      if (ev === 'fail') toast(P(t.err), { icon: 'alert' });
    });
    renderAll();
  };
  if (v.state === 'stopping') {
    const st = taskFor('vm', v.name);
    if (st) st.listeners.push((ev) => { if (ev === 'done') go(); });
    else go();
  } else go();
  toast(L(`${v.name} 没有运行，先启动它，然后${what}。`, `${v.name} isn’t running; starting it first, then it will ${what}.`), { icon: 'power' });
}
function vmTerm(vmn, ws) {
  const v = getVm(vmn);
  if (!v) return;
  const cmd = ws ? `pvm workspace ssh ${ws}` : `pvm ssh ${vmn}`;
  whenRunning(v, () => toast(L(`已在终端里打开 ${vmn}（${cmd}）`, `Opened ${vmn} in a terminal (${cmd})`), { icon: 'terminal' }), L('打开终端', 'open a terminal'));
}
function vmFiles(vmn) {
  const v = getVm(vmn);
  if (!v) return;
  whenRunning(v, () => toast(L(`已在资源管理器里打开 ${vmn} 的文件（演示）`, `Opened ${vmn}’s files in Explorer (demo)`), { icon: 'files' }), L('打开文件', 'open its files'));
}
function vmUseQemu(v, tag) {
  if (!v) return;
  v.qemu = tag;
  if (buildOk(vmBuild(v))) v.err = null;
  quickTask(tag === 'default' ? [`${v.name} 改用默认 QEMU 构建`, `${v.name}: use the default QEMU build`] : [`${v.name} 改用 QEMU ${tag}`, `${v.name}: use QEMU ${tag}`], { type: 'vm', id: v.name },
    [`pvm qemu use ${tag} --vm ${v.name}${v.avx ? ' --avx' : ''}`], [['更新虚拟机配置', 'Updating the VM', 600, [`${v.name}: qemu ${tag === 'default' ? `default (${D().defaultBuild})` : tag}`]]],
    () => toast(L(`${v.name} 下次启动用 QEMU ${vmBuild(v)}`, `${v.name} uses QEMU ${vmBuild(v)} from its next start`)));
  renderAll();
}
function vmAvx(v, on) {
  const tag = v.qemu;
  const running = v.state === 'running';
  v.avx = on;
  const cmds = [];
  if (running) cmds.push(`pvm stop ${v.name}`);
  cmds.push(`pvm qemu use ${tag} --vm ${v.name} ${on ? '--avx' : '--no-avx'}`);
  if (running) cmds.push(`pvm start ${v.name} --no-wait`);
  const st = [];
  if (running) st.push(['停止', 'Stopping', 700, [`${v.name} stopped`]]);
  st.push([on ? '打开 AVX' : '关闭 AVX', on ? 'Turning AVX on' : 'Turning AVX off', 700, [on ? 'guest kernel: clearcpuid=user_shstk,ibt' : 'avx off']]);
  if (running) st.push(['启动', 'Starting', 1200, [`${v.name} is running`]]);
  if (running) v.state = 'starting';
  quickTask([on ? `${v.name} 打开 AVX` : `${v.name} 关闭 AVX`, on ? `${v.name}: AVX on` : `${v.name}: AVX off`], { type: 'vm', id: v.name }, cmds, st, () => {
    if (running) { v.state = 'running'; v.up = 0; }
    toast(on ? L(`${v.name} 已打开 AVX`, `AVX is on for ${v.name}`) : L(`${v.name} 已关闭 AVX`, `AVX is off for ${v.name}`));
  });
  renderAll();
}
function setDefaultVm(name) {
  D().defaultVm = name;
  quickTask(name ? ['设置默认虚拟机', 'Set the default VM'] : ['取消默认虚拟机', 'Clear the default VM'], null, [name ? `pvm default-vm ${name}` : 'pvm default-vm --clear'], [['保存', 'Saving', 400, [name ? `default vm: ${name}` : 'default vm cleared']]],
    () => toast(name ? L(`默认虚拟机是 ${name}`, `${name} is the default VM`) : L('已取消默认虚拟机', 'No default VM')));
  renderAll();
}
/* createVm runs a create from the wizard's request, or again from the one a failed create kept */
function createVm(req) {
  const d = D();
  const f = req;
  if (!f || !d.builds.length) return;
  const t = createTask(JSON.parse(JSON.stringify(f)));
  S.creates[f.name] = t.id;
  S.ui.create = { task: t.id, name: f.name };
  S.ui.runOut = false;
  renderAll();
  if (S.ui.view === 'create') focusMain();
}
/* createTask runs the commands of a create in order: pvm create (which bakes the
   image when it is not prepared), the exit, the App settings that differ from
   pvm's, the start and the programs */
function createTask(f, o = {}) {
  const d = D();
  const name = f.name;
  const img = d.images.find((i) => i.spec === f.image);
  const bakes = !!img && !img.ready;
  const progs = CATALOG.filter((p) => f.progs[p]);
  const trees = [[stepNode('bake', 'Prepare golden image', null, bakes ? bakeNodes() : []), stepNode('disk', 'Create disk', 3)]];
  const ph = bakes ? bakePhases(f.image, 0) : [{ path: 'bake', label: ['准备镜像', 'Preparing the image'], skip: `${f.image} is prepared`, ms: 0 }];
  ph.push({ path: 'disk', label: ['创建磁盘', 'Creating the disk'], ms: msFor(3), detail: `${f.disk} GB`, out: [`created ${name}`],
    end: () => d.vms.push(vm(name, { image: f.image, gv: img && img.golden.length ? img.golden[0].v : 1, user: f.user || 'dev', cpus: f.cpus, mem: f.mem, disk: f.disk, used: 3.1, ip: `100.99.1.${14 + d.vms.length}`, qemu: f.qemu, avx: false, asked: progs })) });
  let c = 1;
  if (f.exit !== 'default') {
    trees.push(null);
    ph.push({ c, label: ['设置出口', 'Setting the exit'], ms: 500, out: [`${name}: route saved (-> ${f.exit})`], end: () => { const v = getVm(name); if (v) v.route = f.exit; } });
    c += 1;
  }
  if (setFlags(PVMSET(), f.set).length) {
    trees.push(null);
    ph.push({ c, label: ['写入应用设置', 'Applying the app settings'], ms: 400, out: ['app settings saved'], end: () => { const v = getVm(name); if (v) v.set = { ...f.set }; } });
    c += 1;
  }
  trees.push(startTree());
  /* a VM whose first boot failed fails again: starting it does not rerun cloud-init */
  const made = getVm(name);
  const broken = !!(made && made.rec && made.rec.kind === 'recreate');
  ph.push(...startPhases(name, c, { tag: f.qemu === 'default' ? d.defaultBuild : f.qemu, fail: (d.bootFail && !d.failedOnce.has(name)) || broken ? firstBootFailure(name) : null }));
  if (progs.length) {
    trees.push(installTree(progs));
    ph.push(...installPhases(name, progs, c + 1, false));
  }
  /* a resumed create runs from the first command it has not done */
  const from = o.from || 0;
  const phases = ph.filter((p) => (p.c || 0) >= from).map((p) => ({ ...p, c: (p.c || 0) - from }));
  if (from) phases[0].pre = [`resuming the creation of ${name}`, ...(phases[0].pre || [])];
  const t = startTask({
    kind: 'create', title: [`新建 ${name}`, `Create ${name}`], obj: { type: 'vm', id: name }, cmds: createCmd(f).slice(from), steps: phases, trees: trees.slice(from),
    onDone() {
      if (!d.defaultVm) d.defaultVm = name;
      delete S.creates[name];
      d.jobs = d.jobs.filter((j) => j.name !== name);
      toast(L(`${name} 建好了`, `${name} is ready`));
    },
    onFail(t2) {
      if (t2.cancelled) return;
      keepJob(t2, from);
      if (S.ui.create && S.ui.create.task === t2.id) S.ui.runOut = true;
    },
  });
  t.req = f;
  t.firstUse = bakes && !from;
  return t;
}
/* the daemon keeps a create that failed, with the steps it got through */
function keepJob(t, from) {
  const f = t.req;
  const phases = jobPhases(f);
  const at = Math.min(phases.length - 1, from + Math.max(0, t.failCmd));
  const root = t.failPath.split('/')[0];
  const step = phases[at].includes(root) ? root : at === 0 ? 'image' : phases[at][0] === 'gateway' ? 'boot' : phases[at][0];
  const job = { name: f.name, status: 'failed', req: JSON.parse(JSON.stringify(f)), done: phases.slice(0, at).flat(), at: step, error: t.error, vmCreated: !!getVm(f.name), ago: ['刚刚', 'just now'] };
  D().jobs = D().jobs.filter((j) => j.name !== f.name).concat(job).sort((a, b) => a.name.localeCompare(b.name));
}
/* the first command of a kept create that has steps left */
const firstUndone = (j) => Math.max(0, jobPhases(j.req).findIndex((ids) => !ids.every((id) => j.done.includes(id))));
/* resumeJob goes on with a create the daemon kept, as pvm create --resume does */
function resumeJob(j) {
  if (!j || j.status === 'running' || taskFor('vm', j.name)) return null;
  const t = createTask(JSON.parse(JSON.stringify(j.req)), { from: firstUndone(j) });
  j.status = 'running';
  S.creates[j.name] = t.id;
  if (S.ui.create && S.ui.create.name === j.name) { S.ui.create.task = t.id; S.ui.runOut = false; }
  return t;
}
/* cancelCreate stops a create that runs. The daemon waits for it to end, then
   forgets it and, when asked, deletes the VM it made; else that VM stays. */
function cancelCreate(t, alsoDelete = false) {
  if (!t || t.state !== 'run') return;
  const now = performance.now();
  const name = t.obj.id;
  const c = Math.max(0, runningCmd(t));
  const st = t.steps[t.i];
  const n = st ? phaseNode(t, st) : null;
  if (n && n.state === 'running') Object.assign(n, { state: 'failed', elapsed: ((now - n.began) * SPEED) / 1000, rate: 0 });
  if (t.cmdTimes[c]) t.cmdTimes[c].ended = now;
  Object.assign(t, { state: 'fail', cancelled: true, failCmd: c, failPath: '', error: `creation of ${name} cancelled`, err: ['创建已取消', 'Creation cancelled'], remaining: t.cmds.slice(c + 1), ended: now });
  t.out.push({ k: 'w', s: `cancelled: pvm create --cancel ${name}`, c });
  const v = getVm(name);
  if (v && v.state === 'starting') v.state = 'stopped';
  t.vmCreated = !!v;
  D().jobs = D().jobs.filter((j) => j.name !== name);
  delete S.creates[name];
  if (t.onFail) t.onFail(t);
  emit(t, 'fail');
  const del = alsoDelete && !!v;
  quickTask([`取消创建 ${name}`, `Cancel create ${name}`], { type: 'job', id: name }, [`pvm create --cancel ${name}${alsoDelete ? ' --delete' : ''}`], [['取消', 'Cancelling', 600, [`cancelled create job ${name}${del ? ' and deleted VM' : ''}`]]], () => {
    if (del) dropVm(name);
    toast(del ? L(`已取消创建并删除 ${name}`, `Cancelled creating ${name} and deleted it`) : v ? L(`已取消创建 ${name}；虚拟机 ${name} 留在列表里`, `Cancelled creating ${name}; the VM ${name} stays in the list`) : L(`已取消创建 ${name}`, `Cancelled creating ${name}`));
  });
  renderAll();
  const a = document.activeElement;
  if (!a || a === document.body) {
    const h = S.ui.drawer ? $(`#task-${t.id} .task-head`) : null;
    if (h) h.focus(); else focusMain();
  }
}
/* discardJob cancels a kept create that does not run, in one call that also
   deletes the VM it made when asked. When that delete fails, the cancel has
   gone through and the VM stays. */
function discardJob(j, alsoDelete = false) {
  if (!j) return;
  const name = j.name;
  const made = !!getVm(name);
  const fails = alsoDelete && made && D().cancelDeleteFail.has(name);
  const why = `create job "${name}" was cancelled, but deleting VM "${name}" failed (the disk is in use by another process); remove it with \`pvm rm ${name} -y\``;
  const refocus = () => window.setTimeout(() => {
    const a = document.activeElement;
    if (a && a !== document.body) return;
    const c = S.ui.drawer ? $('#drawer [data-k="drawer-close"]') : null;
    if (c) c.focus(); else focusMain();
  }, 0);
  startTask({ kind: 'task', title: [`取消创建 ${name}`, `Cancel create ${name}`], obj: { type: 'vm', id: name }, cmds: [`pvm create --cancel ${name}${alsoDelete ? ' --delete' : ''}`],
    steps: steps([['取消', 'Cancelling', 600, [`cancelled create job ${name}${alsoDelete && made ? ' and deleted VM' : ''}`], fails ? { fail: { msg: [why, why], out: [`error: ${why}`] } } : {}]]),
    onDone() {
      D().jobs = D().jobs.filter((x) => x !== j);
      if (alsoDelete && made) dropVm(name);
      toast(alsoDelete && made ? L(`已取消创建并删除 ${name}`, `Cancelled creating ${name} and deleted it`) : made ? L(`已取消创建 ${name}；虚拟机 ${name} 留在列表里`, `Cancelled creating ${name}; the VM ${name} stays in the list`) : L(`已取消创建 ${name}`, `Cancelled creating ${name}`));
      refocus();
    },
    onFail() {
      D().jobs = D().jobs.filter((x) => x !== j);
      D().cancelDeleteFail.delete(name);
      toast(L(`已取消创建 ${name}，但没能删除 ${name}；请在虚拟机列表里删除它`, `Creating ${name} was cancelled, but ${name} could not be deleted; delete it from the VM list`), { icon: 'alert', ms: 6000 });
      refocus();
    } });
  renderAll();
}
/* upgradeApps upgrades apps in a VM to their plugin's version; a stopped VM starts first once the user agrees */
function upgradeApps(v, ids, all) {
  if (!v || taskFor('vm', v.name)) return;
  if (v.state === 'stopped') { openDlg('upgradeStart', { vm: v.name, ids, all }); return; }
  runUpgrade(v, ids, all);
}
function runUpgrade(v, ids, all) {
  const list = all ? v.apps.concat(v.cli).filter((p) => appStatus(v, p)) : ids;
  if (!list.length) return;
  quickTask(all ? [`升级 ${v.name} 的全部应用`, `Upgrade all apps in ${v.name}`] : [`升级 ${prog(list[0]).name}`, `Upgrade ${prog(list[0]).name}`], { type: 'vm', id: v.name },
    [`pvm app upgrade ${v.name} ${all ? '--all' : list.join(' ')} -y`],
    list.map((p, i) => [`升级 ${prog(p).name}`, `Upgrading ${prog(p).name}`, 700, [`upgrading ${p}`, ...(i === list.length - 1 ? [`upgraded ${list.join(', ')}`] : [])]]), () => {
      v.appState = v.appState || {};
      list.forEach((p) => { const pl = getPlugin(p); v.appState[p] = { app: '1.1.0', plugin: pl ? pl.ver : '', migrate: false }; });
      toast(all ? L(`${v.name} 的应用都已升级`, `All apps in ${v.name} are upgraded`) : L(`${prog(list[0]).name} 已升级`, `${prog(list[0]).name} is upgraded`));
    });
  renderAll();
}
/* createTemplate reads a VM's settings as a create request, before it is deleted:
   the programs its create asked for, else the ones it has */
function createTemplate(v) {
  const has = (p) => (v.asked ? v.asked.includes(p) : v.apps.includes(p) || v.cli.includes(p));
  return { name: v.name, image: v.image, user: v.user, cpus: v.cpus, mem: v.mem, disk: v.disk, exit: v.route, qemu: v.qemu,
    progs: Object.fromEntries(CATALOG.map((p) => [p, has(p)])), set: { ...PVMSET(), ...v.set } };
}
/* prefillCreate fills the wizard in with a deleted VM's settings, at its first step */
function prefillCreate(r) {
  S.ui.create = null;
  S.ui.runOut = false;
  S.ui.createForm = cwFill(r);
}

/* ===== exits ===== */
/* exitTest tests reachability, with speed as well when asked; the options of
   the test block shape it. node tests one node of a Mihomo exit alone. */
function exitTest(name, speed = false, node = '') {
  const e = getExit(name);
  if (!e || taskFor('exit', name)) return;
  const o = testOpt(name);
  let args = speed ? ' --speed' : '';
  if (e.kind === 'pvm' && o.tr !== 'configured') args += ` --transport ${o.tr}`;
  if (node) args += ` --node "${node}"`;
  if (e.kind === 'mihomo' && !node && o.scope === 'chain') args += ' --chain-only';
  if (e.kind === 'mihomo' && !node && o.conc) args += ` --concurrency ${o.conc}`;
  const gone = e.missing && e.chain.includes(e.missing);
  let st;
  let items;
  if (e.kind === 'mihomo') {
    const names = node ? [node] : o.scope === 'chain' ? e.chain : e.nodes.map((n) => n.n);
    const tested = names.map((n) => e.nodes.find((x) => x.n === n) || { n, ms: 0, udp: false, udpErr: 'not in the subscription' });
    const ok = tested.filter((n) => n.ms > 0);
    const udp = ok.filter((n) => n.udp);
    st = [['测试节点', 'Testing the nodes', 1300, [`testing ${names.length === 1 ? `node ${names[0]}` : `the ${names.length} nodes`} of ${name} through a test core on the gateway: reachability (TCP + UDP) and latency...`,
      ...tested.map((n) => (n.ms ? `  ${n.n}  ok  ${n.ms} ms  udp=${n.udp ? 'ok' : `fail (${n.udpErr})`}` : `  ${n.n}  unreachable`)),
      `${ok.length} of ${names.length} nodes reachable (UDP: ${udp.length}/${names.length})`, 'icmp: not supported by proxy protocol']]];
    if (speed) st.push(['测带宽', 'Measuring bandwidth', 1600, ok.map((n, i) => `  ${n.n}  ${[38, 82, 24, 61, 47, 19][i % 6]}.0 Mbit/s`)]);
    items = [[['可达', 'Reachable'], `${ok.length}/${names.length}`], [['UDP', 'UDP'], `${udp.length}/${names.length}`]];
    if (gone) items.push([['提醒', 'Note'], [`${e.missing} 已不在订阅中，随时可能失效`, `${e.missing} left the subscription and may stop working`]]);
  } else {
    const ip = e.base ? e.base.ip : '203.0.113.21';
    const place = e.base ? e.base.place : 'Singapore, SG';
    const own = e.transport === 'auto' ? 'udp' : e.transport || 'udp';
    const trs = e.kind === 'warp' ? ['udp'] : o.tr === 'both' ? ['udp', 'tcp'] : [o.tr === 'configured' ? own : o.tr];
    const ms = (tr, k) => (e.kind === 'warp' ? 44 : 18) + (tr === 'tcp' ? 13 : 0) + k;
    const line = (tr) => `${trs.length > 1 ? '  ' : ''}${tr}  handshake=${ms(tr, 0)}ms  tcp=${ms(tr, 4)}ms  udp=${ms(tr, 6)}ms  icmp=${ms(tr, 3)}ms`;
    st = [['握手并测 TCP、UDP 和 ICMP', 'Handshake, then TCP, UDP and ICMP', 1100, [trs.length > 1 ? `testing ${name} over udp and tcp in parallel...` : `testing ${name} over ${trs[0]}...`, ...trs.map(line)]],
      ['查询出口 IP 和位置', 'Looking up the exit IP and place', 600, [`public ip ${ip} (${place})`]]];
    if (speed) st.push(['测速', 'Measuring speed', 1400, ['download 182 Mbit/s, upload 41 Mbit/s']]);
    items = [...trs.map((tr) => [[tr.toUpperCase(), tr.toUpperCase()], [`握手 ${ms(tr, 0)} ms · TCP ${ms(tr, 4)} ms · UDP ${ms(tr, 6)} ms · ICMP ${ms(tr, 3)} ms`, `handshake ${ms(tr, 0)} ms · TCP ${ms(tr, 4)} ms · UDP ${ms(tr, 6)} ms · ICMP ${ms(tr, 3)} ms`]]), [['出口 IP', 'Exit IP'], `${ip} · ${place}`]];
    if (speed) items.push([['下载', 'Download'], '182 Mbit/s'], [['上传', 'Upload'], '41 Mbit/s']);
  }
  e.test = null;
  startTask({ kind: 'exittest', title: [`测试 ${name}`, `Test ${name}`], obj: { type: 'exit', id: name }, cmds: [`pvm exit test ${name}${args}`], steps: steps(st), onDone() {
    e.test = { ok: !gone, items };
  } });
  renderAll();
}
/* ===== images ===== */
const getImg = (spec) => D().images.find((i) => i.spec === spec);
function imgBake(spec, fresh) {
  const img = getImg(spec);
  if (!img || taskFor('image', spec)) return;
  const v = (img.golden.length ? img.golden[0].v : 0) + 1;
  quickTask([`制作 ${spec} 的黄金镜像`, `Bake golden image ${spec}`], { type: 'image', id: spec }, [`pvm image build ${spec}${fresh ? ' --fresh' : ''}`], [
    ...(img.base ? [] : [['下载基础镜像', 'Downloading the base image', 1400, [`downloaded the ${spec} cloud image`, 'verified SHA256SUMS']]]),
    ['启动构建虚拟机', 'Booting the build VM', 900, [fresh ? 'starting over (--fresh)' : 'build vm up']],
    ['安装软件包', 'Installing packages', 1800, ['upgraded and installed 615 packages']],
    ['压平磁盘', 'Flattening the disk', 800, [`prepared ${spec} golden v${v}`]],
  ], () => { bakeDone(img); toast(L(`${spec} 的黄金镜像 v${v} 做好了`, `Golden image v${v} of ${spec} is ready`)); });
  renderAll();
}
function imgFetch(spec) {
  const img = getImg(spec);
  if (!img || taskFor('image', spec)) return;
  quickTask([`下载 ${spec} 的基础镜像`, `Fetch base image ${spec}`], { type: 'image', id: spec }, [`pvm image fetch ${spec}`],
    [['下载基础镜像', 'Downloading the base image', 1600, [`downloaded the ${spec} cloud image`, 'verified SHA256SUMS']]],
    () => { img.base = spec.startsWith('debian') ? '410 MB' : '600 MB'; toast(L(`${spec} 的基础镜像下载好了`, `The base image of ${spec} is downloaded`)); });
  renderAll();
}
function imgDefault(spec) {
  const d = D();
  quickTask(spec ? [`默认镜像改为 ${spec}`, `Set the default image to ${spec}`] : ['取消默认镜像', 'Clear the default image'], { type: 'image', id: spec || d.defaultImage }, [spec ? `pvm image default ${spec}` : 'pvm image default --clear'],
    [['保存', 'Saving', 400, [spec ? `default image: ${spec}` : 'default image cleared']]], () => {
      d.defaultImage = spec || null;
      toast(spec ? L(`不写 --image 的新建现在用 ${spec}`, `A create without --image now uses ${spec}`) : L('不再有默认镜像', 'There is no default image now'));
    });
  renderAll();
}

/* ===== updates ===== */
const updBusy = () => !!taskFor('update', 'pvm');
function updCheck() {
  const d = D();
  if (updBusy()) return;
  const cur = `v${d.ver.cli}`;
  const to = d.update ? `v${d.update}` : cur;
  quickTask(['检查更新', 'Check for updates'], { type: 'update', id: 'pvm' }, ['pvm upgrade --check'], [['询问发布页', 'Asking the releases', 900, [`current: ${cur}, target: ${to}`, ...(d.update ? [] : ['already up to date'])]]],
    () => toast(d.update ? L(`有新版本 ${d.update}`, `${d.update} is available`) : L('已经是最新版本', 'Already up to date')));
  renderAll();
}
function updDownload() {
  const d = D();
  if (updBusy() || !d.update) return;
  quickTask(['下载 PVM Desktop 更新', 'Download the PVM Desktop update'], { type: 'update', id: 'pvm' }, ['pvm upgrade --desktop -y'],
    [['下载安装包', 'Downloading the installer', 1800, ['downloading pvm_windows_amd64_setup.exe...']], ['校验', 'Verifying', 600, [`verified and saved ~/.pvm/downloads/v${d.update}/pvm_windows_amd64_setup.exe`]]],
    () => { d.updateReady = true; toast(L('安装包已下载并校验', 'The installer is downloaded and verified')); });
  renderAll();
}
function updCli() {
  const d = D();
  if (updBusy() || !d.update) return;
  const to = d.update;
  quickTask(['升级命令行和守护进程', 'Upgrade the CLI and daemon'], { type: 'update', id: 'pvm' }, ['pvm upgrade -y'],
    [['下载', 'Downloading', 1400, [`current: v${d.ver.cli}, target: v${to}`, `downloaded v${to}`]], ['替换并重启守护进程', 'Replacing and restarting the daemon', 1000, ['daemon restarted']]],
    () => { d.ver.cli = to; d.ver.daemon = to; toast(L(`pvm 和守护进程已升到 ${to}`, `pvm and the daemon are now ${to}`)); });
  renderAll();
}
/* installUpdate plays the installer: the app closes, the installer replaces it
   and the app opens again */
function installUpdate() {
  const d = D();
  const to = d.update;
  hideWin();
  deskNote(L(`PVM Desktop 已关闭，安装程序正在安装 ${to}（演示）。`, `PVM Desktop closed; the installer is installing ${to} (demo).`));
  window.setTimeout(() => {
    d.ver = { desktop: to, cli: to, daemon: to };
    d.update = null;
    d.updateReady = false;
    showWin();
    renderAll();
    toast(L(`已更新到 ${to}`, `Updated to ${to}`));
  }, 2600);
}

/* ===== plugins ===== */
/* syncSources fetches each source's index again and checks it against its key */
function syncSources(list, all) {
  if (!list.length) return;
  const n = (s) => Math.max(1, s.apps);
  quickTask(all ? ['同步全部来源', 'Sync app sources'] : [`同步来源 ${list[0].name}`, `Sync app source ${list[0].name}`], { type: 'source', id: all ? '*' : list[0].name },
    list.map((s) => `pvm app source sync ${s.name}`),
    list.map((s) => [`同步 ${s.name}`, `Syncing ${s.name}`, 900, ['fetched index.json and index.json.sig', `signature ok (${s.fp})`, `${s.name}: ${n(s)} app${n(s) === 1 ? '' : 's'}`]]), () => {
      list.forEach((s) => Object.assign(s, { err: '', synced: ['刚刚', 'just now'], apps: n(s) }));
      toast(all ? L('来源都已同步', 'All sources are synced') : L(`来源 ${list[0].name} 已同步`, `Synced the source ${list[0].name}`), { icon: 'refresh' });
    });
  renderAll();
}

/* ===== a folder from Explorer ===== */
/* wsIdFor makes a workspace id from a folder's name, as the app does */
function wsIdFor(dir) {
  const base = dir.split(/[\\/]/).filter(Boolean).pop() || '';
  let id = base.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 28);
  if (!/^[a-z]/.test(id)) id = 'workspace';
  const taken = new Set(D().ws.map((w) => w.id));
  let out = id;
  for (let n = 2; taken.has(out); n += 1) out = `${id}-${n}`;
  return out;
}
function wsFromExplorer(dir) {
  showWin();
  goView('ws');
  if (D().vms.length) openDlg('ws', { host: dir });
}

function setDefaultExit(to) {
  const d = D();
  if (d.defaultExit === to) return;
  d.defaultExit = to;
  quickTask(['更改默认出口', 'Change the default exit'], { type: 'exit', id: '__default' }, [`pvm route default --via ${to}`], [['切换', 'Switching', 700, [`default route -> ${to}`]], ['检查连接', 'Checking the connection', 500, ['ok']]],
    () => toast(L(`默认出口现在是 ${exitLabel(to)}`, `The default exit is now ${exitLabel(to)}`)));
  renderAll();
}
function exitSet(e, flags, title, after) {
  quickTask(title, { type: 'exit', id: e.name }, [`pvm exit set ${e.name} ${flags}`], [['保存', 'Saving', 500, ['saved']]], after);
  renderAll();
}
const ipToInt = (s) => {
  const m = String(s).match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/);
  if (!m) return null;
  const p = m.slice(1).map(Number);
  if (p.some((x) => x > 255)) return null;
  return ((p[0] << 24) >>> 0) + (p[1] << 16) + (p[2] << 8) + p[3];
};
function inCidr(ip, cidr) {
  const [base, bits] = String(cidr).split('/');
  const a = ipToInt(ip);
  const b = ipToInt(base);
  const n = Number(bits);
  if (a === null || b === null || !(n >= 0 && n <= 32)) return false;
  const mask = n === 0 ? 0 : (0xffffffff << (32 - n)) >>> 0;
  return ((a & mask) >>> 0) === ((b & mask) >>> 0);
}
function ruleHit(r, host) {
  if (r.type === 'any') return true;
  const h = host.toLowerCase();
  const v = String(r.value).toLowerCase();
  if (!v) return false;
  if (r.type === 'cidr') return inCidr(h, v);
  if (ipToInt(h) !== null) return false;
  if (r.type === 'domain-suffix') return h === v || h.endsWith(`.${v}`);
  if (r.type === 'domain-prefix') return h.startsWith(v);
  return h.includes(v);
}
function ruleError(r) {
  if (r.type === 'any') return '';
  const v = String(r.value || '');
  if (!v) return L('填一个值。', 'Fill in a value.');
  if (r.type === 'cidr') {
    const [base, bits] = v.split('/');
    if (ipToInt(base) === null || !/^\d{1,2}$/.test(bits || '') || Number(bits) > 32) return L('IP 段要写成 203.0.113.0/24 这样。', 'Write an IP range like 203.0.113.0/24.');
  } else if (!/^[a-z0-9.-]+$/i.test(v)) return L('域名只能有字母、数字、点和连字符。', 'A domain has only letters, digits, dots and hyphens.');
  return '';
}
function refreshRulesMeta() {
  const scope = ruleScope();
  const dr = S.ui.rulesDrafts[scope];
  if (!dr) return;
  const rs = rulesStatus(dr, scope);
  const save = $('#view [data-a="rules-save"]');
  if (save && !taskFor('rules', scope)) save.disabled = !rs.dirty || !!rs.bad;
  $$('#view [data-i="rule"]').forEach((inp) => {
    const r = dr.find((x) => x.id === inp.dataset.id);
    inp.setAttribute('aria-invalid', String(!!(r && r.value !== '' && ruleError(r))));
  });
  const st = $('#rulesState');
  if (st) { st.textContent = rs.text; st.classList.toggle('err-text', !!rs.bad); }
  const cm = $('#rulesCmds');
  if (cm) cm.innerHTML = rulesCmdsHtml(dr, scope);
}
/* installQemu reports as pvm qemu install does. This host has set up no QEMU before,
   so only the download and the unpacking, by their rate, have a time left. */
function installQemu(tag, use, o = {}) {
  if (taskFor('qemu', 'install')) return null;
  const d = D();
  const useIt = use || !d.builds.length;
  const via = o.via ? ` --via ${o.via}` : '';
  const cmd = o.file ? `pvm qemu install --file ${o.file}${useIt ? ' --use' : ''}` : `pvm qemu install ${useIt && !o.file && o.via ? '--use' : tag}${useIt && !o.via ? ' --use' : ''}${via} -y`;
  const asset = `pvm-qemu-${tag}-windows-amd64.tar.gz`;
  const trees = [[stepNode('download', 'Download'), stepNode('verify', 'Attestation and checksum checks'), stepNode('unpack', 'Unpacking'), stepNode('probe', 'Capability probe and test start')]];
  const ph = [
    o.file ? { path: 'download', label: ['读取压缩包', 'Reading the archive'], skip: o.file, ms: 0 }
      : { path: 'download', label: ['下载', 'Downloading'], ms: 1400, pre: [`downloading ${asset}`], detail: asset, m: { kind: 'bytes', total: 72 * MiB, wait: 0.15 } },
    { path: 'verify', label: ['校验', 'Verifying'], ms: 500, pre: [`verifying ${o.file ? o.file : asset}`], out: ['attestation ok', 'sha256 ok'] },
    { path: 'unpack', label: ['解压', 'Unpacking'], ms: 900, detail: asset, doneDetail: 'verifying file checksums', m: { kind: 'bytes', total: 148 * MiB } },
    { path: 'probe', label: ['检查构建', 'Checking the build'], ms: 800, pre: [`checking ${tag}`], out: [`installed QEMU ${tag}${useIt ? ' and made it the default' : ''}`] },
  ];
  const t = startTask({ kind: 'task', title: [`安装 QEMU ${tag}`, `Install QEMU ${tag}`], obj: { type: 'qemu', id: 'install' }, cmds: [cmd], steps: ph, trees, onDone() {
    if (!d.builds.some((b) => b.tag === tag)) d.builds.push({ tag, rec: tag === '11.1', size: tag === '11.1' ? '148 MB' : '141 MB', at: ['刚刚', 'just now'] });
    d.builds.sort((a, b) => (a.tag < b.tag ? 1 : -1));
    if (useIt) d.defaultBuild = tag;
    d.vms.forEach((v) => { if (v.err && buildOk(vmBuild(v))) v.err = null; });
    toast(L(`QEMU ${tag} 装好了`, `QEMU ${tag} installed`));
  } });
  renderAll();
  return t;
}

/* ===== apps ===== */
function toggleFav(appId) {
  const d = D();
  if (isFav(appId)) {
    d.favs = d.favs.filter((x) => x !== appId);
    toast(L(`已从收藏移除 ${appName(appId)}（${appVm(appId)}）`, `Removed ${appName(appId)} (${appVm(appId)}) from favorites`), { icon: 'star' });
  } else {
    d.favs.push(appId);
    toast(L(`已固定到收藏：${appName(appId)}（${appVm(appId)}）`, `Pinned ${appName(appId)} (${appVm(appId)}) to favorites`), { icon: 'star' });
  }
  renderView();
  renderLauncher();
}
function doLaunch(appId, src, opts) {
  if (src === 'launcher') toggleLauncher(false);
  launch(appId, src, opts);
}
function openDesk(id) {
  if (id === 'pvm') { showWin(); focusMain(); return; }
  if (id === 'folder') { deskNote(L(`演示：在资源管理器里打开 ${DESK_FOLDER}。右键它可以创建 PVM 工作区。`, `Demo: opens ${DESK_FOLDER} in Explorer. Right-click it to create a PVM workspace.`)); return; }
  const sc = D().shortcuts.find((s) => s.id === id);
  if (sc) launch(sc.app, 'desk');
}
function selectDesk(id) {
  S.ui.deskSel = id;
  $$('#deskIcons .desk-icon').forEach((b) => b.setAttribute('aria-selected', String(b.dataset.id === id)));
}
function moveIn(arr, id, target, before) {
  const from = arr.indexOf(id);
  if (from < 0) return -1;
  arr.splice(from, 1);
  let to = arr.indexOf(target);
  if (to < 0) { arr.splice(from, 0, id); return -1; }
  if (!before) to += 1;
  arr.splice(to, 0, id);
  return to;
}

/* ===== scenario, language, theme ===== */
function freshUi(view) {
  return {
    view, vm: null, vmTab: 'overview', exitSel: 'my-exit', exitsTab: 'exits', vmLayout: 'rows',
    appQ: '', appVm: 'all', appGroup: 'flat', launcher: false, launchQ: '', drawer: false, openTask: null,
    winHidden: false, winMax: S.ui.winMax, deskSel: null, nodeQ: '', diag: null, diagVm: 'dev1', create: null,
    createForm: null, runOut: false, outOpen: {}, testOpt: {}, ruleSel: '', rulesDrafts: {}, plQ: '', plShow: 'all',
  };
}
function setScenario(id) {
  if (S.dlg) closeDlg();
  closeMenus();
  S.scen = id;
  S.d = freshData(id);
  S.d.settings.theme = document.documentElement.getAttribute('data-pvm') || 'system';
  S.launches = [];
  S.appWins = [];
  S.notes = [];
  S.creates = {};
  S.ui = freshUi(id === 'nodegone' || id === 'legacy' ? 'exits' : id === 'errors' ? 'vms' : 'apps');
  if (id === 'nodegone') S.ui.exitSel = 'my-sub';
  if (id === 'legacy') S.ui.exitsTab = 'rules';
  if (id === 'empty') S.ui.exitSel = 'direct';
  $('#win').hidden = false;
  renderProto();
  renderAll();
  const sc = SCENES.find((x) => x[0] === id);
  announce(L(`场景：${sc[1]}。${sc[3]}`, `Scenario: ${sc[2]}. ${sc[4]}`));
}
function setLang(l) {
  LANG = l === 'en' ? 'en' : 'zh';
  document.documentElement.lang = LANG === 'zh' ? 'zh-CN' : 'en';
  store('lang', LANG);
  closeMenus();
  staticLabels();
  renderProto();
  renderAll();
  if (S.dlg) renderDlg();
}
function setTheme(t) {
  const root = document.documentElement;
  if (t === 'light' || t === 'dark') root.setAttribute('data-pvm', t); else root.removeAttribute('data-pvm');
  D().settings.theme = t;
  store('theme', t);
  renderProto();
  if (S.ui.view === 'settings') renderView();
}

/* ===== dialogs: input that keeps the caret ===== */
function rerenderDlgKeepCaret() {
  const a = document.activeElement;
  const k = a && a.dataset ? a.dataset.k : null;
  let s = null;
  let en = null;
  try { s = a.selectionStart; en = a.selectionEnd; } catch (e) { /* not a text field */ }
  renderDlg();
  if (!k) return;
  const el = $(`#dlg [data-k="${k}"]`);
  if (!el) return;
  el.focus();
  try { if (s !== null && s !== undefined) el.setSelectionRange(s, en); } catch (e) { /* not a text field */ }
}
function focusDlgFirst() {
  const dlg = $('#dlg');
  const f = dlg.querySelector('[data-autofocus]') || dlg.querySelector('.dlg-body input:not([type=hidden]):not([disabled]), .dlg-body select, .dlg-body textarea, .dlg-body .type-card') || dlg.querySelector('.dlg-foot .btn--primary:not([disabled])');
  if (f) f.focus();
}
const wgConf = (e) => `[Interface]\nPrivateKey = YOUR_PRIVATE_KEY\nAddress = 100.99.1.20/32\nDNS = 100.99.1.1\n\n[Peer]\nPublicKey = SERVER_PUBLIC_KEY\nEndpoint = ${e.endpoint}\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25`;
const IMPORTED_NODES = [{ n: 'HK 01', ms: 44 }, { n: 'JP 01', ms: 63 }, { n: 'JP 02', ms: 68 }, { n: 'SG 01', ms: 71 }, { n: 'TW 01', ms: 39 }, { n: 'US 01', ms: 162 }];

/* ===== the action map (data-a) ===== */
const getL = (id) => S.launches.find((l) => l.id === id);
const ACT = {
  noop() {},
  scen: (el) => setScenario(el.dataset.id),
  lang: (el) => setLang(el.dataset.id),
  theme: (el) => setTheme(el.dataset.id),
  nav: (el) => goView(el.dataset.id),
  launcher: () => toggleLauncher(),
  drawer: () => toggleDrawer(),
  'win-min': () => hideWin(),
  'win-close': () => {
    hideWin();
    deskNote(L('PVM Desktop 关到了托盘里，虚拟机和出口照常运行。点任务栏右下角的 p 图标打开托盘菜单。', 'PVM Desktop went to the tray; VMs and exits keep running. Click the p icon at the bottom right of the taskbar for the tray menu.'));
  },
  'win-max': () => {
    S.ui.winMax = !S.ui.winMax;
    const w = $('#win');
    w.classList.toggle('win--max', S.ui.winMax);
    w.style.width = '';
    w.style.height = '';
    renderTitlebar();
    positionDlg();
  },
  launch: (el) => doLaunch(el.dataset.app, el.dataset.src || 'page'),
  'app-menu': (el) => openMenu(el, appMenuItems(el.dataset.app, el.dataset.src || 'page'), { label: L(`${appName(el.dataset.app)} 的操作`, `Actions for ${appName(el.dataset.app)}`) }),
  appGroup: (el) => { S.ui.appGroup = el.dataset.id; renderView(); },
  vmLayout: (el) => { S.ui.vmLayout = el.dataset.id; renderView(); },
  'vm-open': (el) => openVm(el.dataset.vm),
  'vm-tab': (el) => { S.ui.vmTab = el.dataset.id; renderView(); const t = $(`#tab-${el.dataset.id}`); if (t) t.focus(); },
  'vm-start': (el) => { const v = getVm(el.dataset.vm); if (v && v.state === 'stopped') { startVm(v); renderAll(); } },
  'vm-stop': (el) => { const v = getVm(el.dataset.vm); if (v && (v.state === 'running' || v.state === 'failed')) { stopVm(v); renderAll(); } },
  'vm-again': (el) => startAgain(getVm(el.dataset.vm)),
  'vm-term': (el) => vmTerm(el.dataset.vm),
  'vm-files': (el) => vmFiles(el.dataset.vm),
  'vm-menu': (el) => openMenu(el, vmMenuItems(el.dataset.vm), { label: L(`${el.dataset.vm} 的操作`, `Actions for ${el.dataset.vm}`) }),
  'vm-qemu-default': (el) => vmUseQemu(getVm(el.dataset.vm), 'default'),
  'vm-default': (el) => setDefaultVm(el.dataset.id === 'set' ? el.dataset.vm : null),
  'show-task': (el) => { if (el.dataset.id) showTask(el.dataset.id); },
  dlg: (el) => openDlg(el.dataset.id, { vm: el.dataset.vm, appId: el.dataset.app, snap: el.dataset.snap, exit: el.dataset.exit, ws: el.dataset.ws, tag: el.dataset.tag, spec: el.dataset.spec, v: Number(el.dataset.v || 0), group: el.dataset.group, plugin: el.dataset.plugin, source: el.dataset.source }),
  'cli-menu': (el) => openMenu(el, [{ label: L(`从 ${appVm(el.dataset.app)} 卸载…`, `Uninstall from ${appVm(el.dataset.app)}…`), icon: 'trash', danger: true, run: () => openDlg('uninstall', { appId: el.dataset.app }) }], { label: L(`${appName(el.dataset.app)} 的操作`, `Actions for ${appName(el.dataset.app)}`) }),
  'dlg-close': () => closeDlg(),
  'dlg-ok': () => { const d = S.dlg; if (d) DLG[d.kind].ok(d); },

  /* add-exit wizard */
  'wz-type': (el) => {
    const d = S.dlg;
    d.form.type = el.dataset.id;
    d.step = 1;
    d.form.name = freeExitName({ invite: 'shared-exit', vps: 'my-vps', warp: 'my-warp', mihomo: 'my-sub' }[d.form.type]);
    renderDlg();
    focusDlgFirst();
  },
  'wz-back': () => {
    const d = S.dlg;
    if (d.form.type === 'mihomo' && d.step === 2) d.step = 1;
    else { d.step = 0; d.form.type = null; d.importTask = null; }
    renderDlg();
    focusDlgFirst();
  },
  'wz-vps': (el) => { S.dlg.form.vpsMode = el.dataset.id; renderDlg(); },
  'wz-src': (el) => { S.dlg.form.src = el.dataset.id; renderDlg(); },
  'wz-sample': () => {
    S.dlg.form.link = 'https://sub.example.com/api/v1/client/subscribe?token=YOUR_TOKEN';
    renderDlg();
    const i = $('#f-link');
    if (i) i.focus();
  },
  'wz-file': () => { S.dlg.form.file = 'D:\\work\\mihomo.yaml'; renderDlg(); },
  'wz-import': () => {
    const d = S.dlg;
    const f = d.form;
    let host = '';
    if (f.src === 'sub') { try { host = new URL(f.link.trim()).hostname; } catch (e) { return; } }
    const name = f.name;
    const t = startTask({
      kind: 'task', title: [`读取 ${name} 的节点`, `Read nodes for ${name}`], obj: { type: 'exit', id: name },
      cmds: [f.src === 'sub' ? `pvm exit import ${name} --subscription - --list` : `pvm exit import ${name} --file ${f.file} --list`],
      steps: steps(f.src === 'sub'
        ? [['下载订阅', 'Downloading the subscription', 1100, [`fetching the subscription from ${host}`, 'ok']], ['读取节点', 'Reading nodes', 700, [`${IMPORTED_NODES.length} nodes`]]]
        : [['读取文件', 'Reading the file', 600, [`reading ${f.file}`]], ['读取节点', 'Reading nodes', 700, [`${IMPORTED_NODES.length} nodes`]]]),
      onDone() {
        if (S.dlg !== d) return;
        d.nodes = IMPORTED_NODES.map((n) => ({ ...n }));
        d.host = host;
        d.step = 2;
        d.importTask = null;
        f.node = null;
        f.nodeQ = '';
        window.setTimeout(() => { if (S.dlg === d) { renderDlg(); focusDlgFirst(); } }, 0);
      },
    });
    d.importTask = t.id;
    renderDlg();
  },
  'wg-copy': () => { const e = getExit(S.dlg.args.exit); copyText(wgConf(e), L('WireGuard 配置已复制（示例，含占位符）', 'WireGuard config copied (sample with placeholders)')); },
  'wg-save': () => toast(L(`演示：这里会弹出保存对话框，存成 ${S.dlg.form.peer || 'device'}.conf`, `Demo: a save dialog would store ${S.dlg.form.peer || 'device'}.conf`), { icon: 'download' }),
  'invite-copy': () => copyText('pvmx1:EXAMPLE-INVITE-0000', L('邀请已复制（示例）', 'Invite copied (sample)')),
  'hop-move': (el) => {
    const hops = S.dlg.form.hops;
    const i = Number(el.dataset.id);
    const dir = Number(el.dataset.dir);
    const j = i + dir;
    if (j < 0 || j >= hops.length) return;
    [hops[i], hops[j]] = [hops[j], hops[i]];
    renderDlg();
    const same = $(`#dlg [data-a="hop-move"][data-id="${j}"][data-dir="${dir}"]`);
    const other = $(`#dlg [data-a="hop-move"][data-id="${j}"][data-dir="${-dir}"]`);
    (same && !same.disabled ? same : other).focus();
  },
  'hop-rm': (el) => {
    S.dlg.form.hops.splice(Number(el.dataset.id), 1);
    renderDlg();
    const s = $('#dlg [data-k="dlg-add"]');
    if (s) s.focus();
  },
  'hop-add': () => {
    const f = S.dlg.form;
    if (!f.add) return;
    f.hops.unshift(f.add);
    f.add = '';
    renderDlg();
    const s = $('#dlg [data-k="dlg-add"]');
    if (s) s.focus();
  },
  'gm-move': (el) => {
    const ms = S.dlg.form.members;
    const i = Number(el.dataset.id);
    const dir = Number(el.dataset.dir);
    const j = i + dir;
    if (j < 0 || j >= ms.length) return;
    [ms[i], ms[j]] = [ms[j], ms[i]];
    const m = ms[j];
    renderDlg();
    const same = $(`#dlg [data-k="gm-${dir < 0 ? 'up' : 'dn'}-${m}"]`);
    const other = $(`#dlg [data-k="gm-${dir < 0 ? 'dn' : 'up'}-${m}"]`);
    (same && !same.disabled ? same : other).focus();
    announce(L(`${m} 移到第 ${j + 1} 位`, `${m} moved to position ${j + 1}`));
  },
  'gm-rm': (el) => {
    const ms = S.dlg.form.members;
    const i = Number(el.dataset.id);
    const m = ms[i];
    ms.splice(i, 1);
    renderDlg();
    const next = ms[i] || ms[i - 1];
    const f = next ? $(`#dlg [data-k="gm-rm-${next}"]`) : $('#dlg [data-k="dlg-add"]');
    if (f) f.focus();
    announce(L(`已移除 ${m}`, `Removed ${m}`));
  },
  'gm-add': () => {
    const f = S.dlg.form;
    if (!f.add) return;
    f.members.push(f.add);
    f.add = '';
    renderDlg();
    const s = $('#dlg [data-k="dlg-add"]');
    const ok = $('#dlg .dlg-foot .btn--primary:not([disabled])');
    if (s && !s.disabled) s.focus(); else if (ok) ok.focus();
  },
  'open-legacy': () => {
    closeDlg();
    S.ui.exitsTab = 'rules';
    S.ui.ruleSel = '';
    goView('exits');
    const it = $('#view [data-a="rg-sel"][data-id=""]');
    if (it) it.focus();
  },
  'open-group': (el) => {
    closeDlg();
    S.ui.exitsTab = 'exits';
    S.ui.exitSel = el.dataset.id;
    goView('exits');
    const it = $(`#view [data-a="exit-sel"][data-id="${el.dataset.id}"]`);
    if (it) it.focus();
  },
  'ws-browse': () => { S.dlg.form.host = 'D:\\work\\reports'; rerenderDlgKeepCaret(); },

  /* task drawer */
  'task-toggle': (el) => {
    const t = D().tasks.find((x) => x.id === el.dataset.id);
    if (!t) return;
    S.ui.openTask = S.ui.openTask === t.id ? null : t.id;
    patchTask(t);
  },
  'task-cancel': (el) => {
    const t = D().tasks.find((x) => x.id === el.dataset.id);
    if (!t) return;
    const l = S.launches.find((x) => x.appTask === t);
    if (l) cancelLaunch(l); else cancelTask(t, 'cancelled');
  },
  'out-toggle': (el) => {
    const t = D().tasks.find((x) => x.id === el.dataset.id.split(':')[0]);
    if (!t) return;
    S.ui.outOpen[el.dataset.id] = el.getAttribute('aria-expanded') !== 'true';
    patchTask(t);
  },
  'task-stop': (el) => {
    const t = D().tasks.find((x) => x.id === el.dataset.id);
    if (!t || t.state !== 'run' || !t.trees) return;
    t.stopAfter = runningCmd(t);
    patchTask(t);
    const h = $(`#task-${t.id} .task-head`);
    if (h) h.focus();
  },
  'tasks-clear': () => {
    D().tasks = D().tasks.filter((t) => t.state === 'run');
    S.ui.openTask = null;
    renderChrome();
    const c = $('#drawer [data-k="drawer-close"]');
    if (c) c.focus();
  },
  copy: (el) => copyText(el.dataset.id, L('命令已复制', 'Command copied')),

  /* VM detail */
  'port-add': (el) => {
    const v = getVm(el.dataset.vm);
    const f = S.ui.portForm || {};
    const h = Number(f.h);
    const g = Number(f.g);
    const bad = (n) => !Number.isInteger(n) || n < 1 || n > 65535;
    let err = '';
    let at = '#pm-h';
    if (!f.h || bad(h)) err = L('主机端口要是 1 到 65535 之间的数字。', 'The host port must be a number from 1 to 65535.');
    else if (!f.g || bad(g)) { err = L('虚拟机端口要是 1 到 65535 之间的数字。', 'The VM port must be a number from 1 to 65535.'); at = '#pm-g'; } else if (D().vms.some((x) => x.ports.some((p) => p.h === h && p.udp === !!f.udp))) err = L(`主机端口 ${h} 已经映射过了。`, `Host port ${h} is already mapped.`);
    if (err) { $('#port-err').textContent = err; $(at).focus(); return; }
    const udp = !!f.udp;
    quickTask([`映射端口 ${h}`, `Map port ${h}`], { type: 'vm', id: v.name }, [`pvm map ${v.name} ${h}:${g}${udp ? ' --udp' : ''}`], [['添加映射', 'Adding the map', 600, [`${udp ? 'udp' : 'tcp'} ${h} -> ${v.name}:${g}`]]], () => {
      v.ports.push({ h, g, udp });
      toast(L(`主机端口 ${h} 已转到 ${v.name}:${g}`, `Host port ${h} now goes to ${v.name}:${g}`));
    });
    S.ui.portForm = { h: '', g: '', udp: false };
    renderAll();
    const hEl = $('#pm-h');
    if (hEl) hEl.focus();
  },
  'port-rm': (el) => {
    const v = getVm(el.dataset.vm);
    const [h, proto] = el.dataset.id.split('/');
    quickTask([`移除端口映射 ${h}`, `Remove port map ${h}`], { type: 'vm', id: v.name }, [`pvm map rm ${h}${proto === 'udp' ? ' --udp' : ''}`], [['移除', 'Removing', 500, ['removed']]], () => {
      v.ports = v.ports.filter((p) => !(String(p.h) === h && (p.udp ? 'udp' : 'tcp') === proto));
      toast(L(`已移除端口映射 ${h}`, `Removed port map ${h}`));
    });
    renderAll();
  },
  'vm-upgrade': (el) => upgradeApps(getVm(el.dataset.vm), [el.dataset.app], false),
  'vm-upgrade-all': (el) => upgradeApps(getVm(el.dataset.vm), [], true),
  'install-rec': () => {
    const d = S.dlg;
    const v = d && getVm(d.form.vm);
    if (!v || taskFor('vm', v.name)) return;
    const recs = installRecs(v, Object.keys(d.form.sel).filter((k) => d.form.sel[k]));
    if (!recs.length) return;
    const next = { ...v.set };
    recs.forEach((r) => { next[r.k] = r.v; });
    quickTask([`更新 ${v.name} 的应用设置`, `Update app settings for ${v.name}`], { type: 'vm', id: v.name }, [`pvm app config ${v.name} ${setFlags(v.set, next).join(' ')}`], [['保存设置', 'Saving settings', 600, ['saved']]], () => {
      v.set = next;
      if (S.ui.setDraft && S.ui.setDraft.vm === v.name) S.ui.setDraft = null;
      toast(L(`${v.name} 采用了建议的设置`, `${v.name} has the recommended settings now`));
      if (S.dlg && S.dlg.kind === 'install') renderDlg();
    });
    renderAll();
    renderDlg();
    const ok = $('#dlg .dlg-foot .btn--primary:not([disabled])');
    if (ok) ok.focus();
  },
  'appset-save': (el) => {
    const v = getVm(el.dataset.vm);
    const dr = vmSetDraft(v);
    const flags = setFlags(v.set, dr.set);
    if (!flags.length) return;
    const next = { ...dr.set };
    quickTask([`更新 ${v.name} 的应用设置`, `Update app settings for ${v.name}`], { type: 'vm', id: v.name }, [`pvm app config ${v.name} ${flags.join(' ')}`],
      [['保存设置', 'Saving settings', 700, ['saved']], ['重新连接已打开的窗口', 'Reconnecting open windows', 500, ['xpra: reconnected']]], () => {
        v.set = next;
        S.ui.setDraft = null;
        toast(L(`${v.name} 的应用设置已保存`, `Saved app settings for ${v.name}`));
      });
    renderAll();
  },

  /* create: another VM starts the wizard again, with the route, build, system and settings kept */
  'create-again': () => {
    const old = S.ui.createForm;
    S.ui.create = null;
    S.ui.createForm = old ? Object.assign(cwDefaults(), { exit: old.exit, check: old.check, qemu: old.qemu, image: old.image, imgTab: old.imgTab, mode: old.mode, own: old.own }) : cwDefaults();
    S.creates = {};
    renderView();
    focusMain();
  },
  /* the wizard keeps what was picked, to change it on its review */
  'create-back': () => { S.ui.create = null; S.ui.runOut = false; if (S.ui.createForm) S.ui.createForm.step = 'review'; renderView(); focusMain(); },
  'create-retry': (el) => { const t = D().tasks.find((x) => x.id === el.dataset.id); if (t && createOffer(t).retry) createVm(t.req); },
  'create-resume': (el) => {
    const t0 = D().tasks.find((x) => x.id === el.dataset.id);
    const t = t0 && t0.req ? resumeJob(getJob(t0.req.name)) : null;
    if (!t) return;
    renderAll();
    if (el.closest('#drawer')) showTask(t.id); else focusMain();
  },
  'create-cancel': (el) => { const t = D().tasks.find((x) => x.id === el.dataset.id); if (t && t.state === 'run') openDlg('cancelCreate', { task: t.id }); },
  'job-resume': (el) => { const t = resumeJob(getJob(el.dataset.vm)); if (t) { renderAll(); showTask(t.id); } },
  /* a VM the create made stays, so that cancel asks first */
  'job-cancel': (el) => {
    const j = getJob(el.dataset.vm);
    if (!j) return;
    if (j.vmCreated || getVm(j.name)) openDlg('cancelJob', { vm: j.name }); else discardJob(j);
  },
  'run-out': () => { S.ui.runOut = !S.ui.runOut; renderView(); },

  /* exits */
  'exit-sel': (el) => { S.ui.exitSel = el.dataset.id; S.ui.nodeQ = ''; renderView(); },
  'exits-tab': (el) => { S.ui.exitsTab = el.dataset.id; renderView(); },
  'rg-sel': (el) => { S.ui.ruleSel = el.dataset.id || ''; renderView(); },
  /* plugins */
  'pl-show': (el) => { S.ui.plShow = el.dataset.id; renderView(); },
  'pl-download': (el) => {
    const p = getPlugin(el.dataset.id);
    if (!p || p.installed || taskFor('plugin', p.id)) return;
    quickTask([`下载 ${p.name} 的插件`, `Install app plugin ${p.id}`], { type: 'plugin', id: p.id }, [`pvm app plugin install ${p.id}`],
      [['下载并校验', 'Downloading and verifying', 900, [`downloaded ${p.id} ${p.ver}`, 'sha256 ok', `installed plugin ${p.id}`]]],
      () => { p.installed = true; toast(L(`${p.name} 的插件已下载`, `Downloaded the plugin of ${p.name}`), { icon: 'plug' }); });
    renderAll();
  },
  'src-sync': (el) => syncSources(D().sources.filter((s) => s.name === el.dataset.id), false),
  'src-sync-all': () => syncSources(D().sources.slice(), true),
  'src-copy': (el) => { const s = D().sources.find((x) => x.name === el.dataset.id); if (s) copyText(s.fp, L('公钥指纹已复制（示例值）', 'Key fingerprint copied (a sample value)')); },
  'pkg-from': (el) => { Object.assign(S.dlg.form, { from: el.dataset.id, err: '' }); renderDlg(); },
  'pkg-file': () => { Object.assign(S.dlg.form, { path: 'D:\\Downloads\\firefox_2.0.0.pvmapp', err: '' }); renderDlg(); },
  'exit-default': (el) => setDefaultExit(el.dataset.id),
  'exit-test': (el) => exitTest(el.dataset.id),
  'exit-speed': (el) => exitTest(el.dataset.id, true),
  'node-test': (el) => exitTest(el.dataset.exit, false, el.dataset.id),
  /* images */
  'img-bake': (el) => imgBake(el.dataset.id, false),
  'img-rebake': (el) => imgBake(el.dataset.id, true),
  'img-fetch': (el) => imgFetch(el.dataset.id),
  'img-default': (el) => imgDefault(el.dataset.id),
  /* updates */
  'upd-check': () => updCheck(),
  'upd-download': () => updDownload(),
  'upd-cli': () => updCli(),
  'exit-rebind': (el) => {
    const e = getExit(el.dataset.id);
    quickTask([`重新绑定 ${e.name}`, `Rebind ${e.name}`], { type: 'exit', id: e.name }, [`pvm exit set ${e.name} --rebind`],
      [['查询出口 IP 和位置', 'Looking up the exit IP and place', 800, [`public ip ${e.base.ip} (${e.base.place})`]], ['保存基线', 'Saving the baseline', 400, ['baseline updated']]],
      () => toast(L(`${e.name} 的基线已更新：${e.base.ip} · ${e.base.place}`, `Baseline of ${e.name}: ${e.base.ip} · ${e.base.place}`)));
    renderAll();
  },
  'exit-menu': (el) => openMenu(el, exitMenuItems(el.dataset.id), { label: L(`${el.dataset.id} 的操作`, `Actions for ${el.dataset.id}`) }),
  'focus-nodes': () => { const q = $('#nodeQ'); if (q) { q.scrollIntoView({ block: 'center', behavior: reduced() ? 'auto' : 'smooth' }); q.focus({ preventScroll: true }); } },
  'node-use': (el) => {
    const e = getExit(el.dataset.exit);
    const n = el.dataset.id;
    e.chain = [n];
    if (e.missing && !e.chain.includes(e.missing)) e.missing = null;
    e.test = null;
    quickTask([`${e.name} 改用 ${n}`, `${e.name}: use ${n}`], { type: 'exit', id: e.name }, [`pvm exit set ${e.name} --chain "${n}"`],
      [['应用节点', 'Applying the node', 700, [`chain: ${n}`]], ['检查连接', 'Checking the connection', 600, ['ok']]], () => toast(L(`${e.name} 现在走 ${n}`, `${e.name} now goes through ${n}`)));
    renderAll();
    const q = $('#nodeQ');
    if (q) q.focus({ preventScroll: true });
  },
  'sub-update': (el) => {
    const e = getExit(el.dataset.id);
    startTask({
      kind: 'subupdate', title: [`更新订阅 ${e.name}`, `Update subscription ${e.name}`], obj: { type: 'exit', id: e.name }, cmds: [`pvm exit update ${e.name}`],
      steps: steps([['下载订阅', 'Downloading the subscription', 1100, [`fetching the subscription from ${e.src.host}`, `ok, ${e.nodes.length} nodes`]], ['比较节点', 'Comparing nodes', 600, [e.missing ? `current node ${e.missing} is still missing; keeping it` : 'no changes']]]),
      onDone() { e.last = { ago: ['刚刚', 'just now'], ok: true, add: [], del: [] }; toast(L(`${e.name} 的订阅已更新`, `Updated the subscription of ${e.name}`)); },
    });
    renderAll();
  },
  'rule-add': () => {
    const dr = rulesDraft();
    const r = { id: nid('r'), type: 'domain-suffix', value: '', to: D().exits[0] ? D().exits[0].name : 'direct' };
    dr.push(r);
    renderView();
    const inp = $(`#view [data-i="rule"][data-id="${r.id}"]`);
    if (inp) inp.focus();
  },
  'rule-move': (el) => {
    const dr = rulesDraft();
    const i = dr.findIndex((r) => r.id === el.dataset.id);
    const j = i + Number(el.dataset.dir);
    if (i < 0 || j < 0 || j >= dr.length) return;
    [dr[i], dr[j]] = [dr[j], dr[i]];
    renderView();
    const btns = $$(`#view [data-a="rule-move"][data-id="${el.dataset.id}"]`);
    const same = btns.find((b) => b.dataset.dir === el.dataset.dir && !b.disabled) || btns.find((b) => !b.disabled);
    if (same) same.focus();
    announce(L(`已移到第 ${j + 1} 条`, `Moved to position ${j + 1}`));
  },
  'rule-rm': (el) => {
    const dr = rulesDraft();
    const i = dr.findIndex((r) => r.id === el.dataset.id);
    if (i < 0) return;
    dr.splice(i, 1);
    renderView();
    const next = dr[i] || dr[i - 1];
    const f = next ? $(`#view [data-a="rule-rm"][data-id="${next.id}"]`) : $('#view [data-a="rule-add"]');
    if (f) f.focus();
    announce(L(`已删除第 ${i + 1} 条，保存后生效`, `Rule ${i + 1} removed; save to apply`));
  },
  'rules-save': () => {
    const scope = ruleScope();
    const dr = rulesDraft(scope);
    const bad = dr.find((r) => ruleError(r));
    if (bad) {
      const st = $('#rulesState');
      if (st) st.textContent = L(`第 ${dr.indexOf(bad) + 1} 条：${ruleError(bad)}`, `Rule ${dr.indexOf(bad) + 1}: ${ruleError(bad)}`);
      const inp = $(`#view [data-i="rule"][data-id="${bad.id}"]`);
      if (inp) inp.focus();
      return;
    }
    const cmds = ruleDiffCmds(savedRules(scope), dr, scope);
    if (!cmds.length) return;
    const next = JSON.parse(JSON.stringify(dr));
    const g = getRuleGroup(scope);
    const word = (c) => (c.includes(' move ') ? ['移动规则', 'Moving a rule'] : c.includes(' remove-rule ') ? ['删除旧规则', 'Removing a rule'] : ['添加规则', 'Adding a rule']);
    startTask({ kind: 'task', title: [`保存规则组 ${g.name}`, `Save rule group ${g.name}`], obj: { type: 'rules', id: scope }, cmds, steps: steps(cmds.map((c) => [...word(c), 350, ['ok']])), onDone() {
      g.rules = next;
      delete S.ui.rulesDrafts[scope];
      toast(L(`规则组 ${g.name} 已保存`, `Rule group ${g.name} saved`), { icon: 'route' });
    } });
    renderAll();
  },
  'rules-reset': () => { delete S.ui.rulesDrafts[ruleScope()]; renderView(); const a = $('#view [data-a="rule-add"]'); if (a) a.focus(); },
  'route-explain': () => {
    const vmn = $('#exVm') ? $('#exVm').value : '';
    const host = ($('#exHost') ? $('#exHost').value : '').trim();
    const out = $('#exOut');
    if (!host) { out.textContent = L('输入一个域名或 IP。', 'Enter a domain or an IP.'); $('#exHost').focus(); return; }
    const v = getVm(vmn);
    const route = v ? vmExit(v) : D().defaultExit;
    /* a VM routed through a rule group meets only its rules, and what none
       matches is blocked; any other VM meets the legacy rules first */
    const g = getRuleGroup(route);
    const rules = g ? g.rules : D().legacy;
    const i = rules.findIndex((r) => ruleHit(r, host));
    const what = (r) => (r.type === 'any' ? ruleTypeName('any') : `${ruleTypeName(r.type)} ${r.value}`);
    const where = (n) => {
      if (n === 'noexit') return L('不联网（拦截）', 'noexit (blocked)');
      if (n === 'direct') return L('直连', 'direct');
      if (n === 'internal') return L('内部 DNS', 'internal DNS');
      const eg = getGroup(n);
      const act = eg ? groupActive(eg) : '';
      if (eg) return act ? L(`出口组 ${n}（当前走 ${act}）`, `exit group ${n} (now ${act})`) : L(`出口组 ${n}`, `exit group ${n}`);
      return L(`出口 ${n}`, `exit ${n}`);
    };
    let to;
    let why;
    if (i >= 0) {
      to = rules[i].to;
      why = g ? L(`命中规则组 ${g.name} 的第 ${i + 1} 条：${what(rules[i])}`, `matches rule ${i + 1} of the rule group ${g.name}: ${what(rules[i])}`) : L(`命中旧的全局规则第 ${i + 1} 条：${what(rules[i])}`, `matches legacy global rule ${i + 1}: ${what(rules[i])}`);
    } else if (g) {
      to = 'noexit';
      why = L(`规则组 ${g.name} 没有规则命中，所以拦截`, `no rule of the rule group ${g.name} matches, so it is blocked`);
    } else {
      to = route;
      why = L(`没有命中规则，走 ${vmn || '虚拟机'} 自己的出口`, `no rule matches, so it uses ${vmn || 'the VM'}’s own exit`);
    }
    const dr = g ? S.ui.rulesDrafts[g.name] : null;
    const dirty = dr && JSON.stringify(dr) !== JSON.stringify(rules);
    out.innerHTML = `<b>${esc(host)}</b> → <b>${esc(where(to))}</b> · ${esc(why)}${dirty ? `<br>${L('按已保存的规则计算。', 'Based on the saved rules.')}` : ''}<br><code>${esc(`pvm route explain ${vmn} ${host}`)}</code>`;
  },

  /* workspaces */
  'ws-push': (el) => wsSync(el.dataset.id, true),
  'ws-pull': (el) => wsSync(el.dataset.id, false),
  'ws-clone': (el) => {
    const w = D().ws.find((x) => x.id === el.dataset.id);
    const dest = `${w.host}-result`;
    quickTask([`取回 ${w.id}`, `Bring back ${w.id}`], { type: 'ws', id: w.id }, [`pvm workspace clone ${w.id} ${dest}`], [['下载', 'Downloading', 1100, ['14 files, 1.2 MB']]], () => toast(L(`已取回到 ${dest}`, `Saved to ${dest}`), { icon: 'folder' }));
    renderAll();
  },
  'ws-term': (el) => { const w = D().ws.find((x) => x.id === el.dataset.id); if (w) vmTerm(w.vm, w.id); },
  'host-folder': (el) => toast(L(`演示：会在资源管理器里打开 ${el.dataset.id}`, `Demo: opens ${el.dataset.id} in Explorer`), { icon: 'folder' }),

  /* QEMU */
  'qemu-install': (el) => installQemu(el.dataset.id, !D().builds.length),
  'qemu-file': () => installQemu('11.1', !D().builds.length, { file: 'D:\\Downloads\\pvm-qemu-11.1-windows-x64.zip' }),
  'qemu-msys2': () => {
    if (taskFor('qemu', 'install')) return;
    startTask({
      kind: 'task', title: ['检测 MSYS2 的 QEMU', 'Detect the MSYS2 QEMU'], obj: { type: 'qemu', id: 'install' }, cmds: ['pvm qemu check official'],
      steps: [{ label: ['查找 MSYS2 UCRT64', 'Looking for MSYS2 UCRT64'], ms: 1000, out: [], fail: { msg: ['没有找到 MSYS2 UCRT64', 'MSYS2 UCRT64 was not found'], out: ['error: official QEMU is not set up: MSYS2 UCRT64 was not found', 'hint: install MSYS2, then run: pacman -S mingw-w64-ucrt-x86_64-qemu'] } }],
      onFail: () => toast(L('没有找到 MSYS2 UCRT64。装好 MSYS2 后再试，或者安装推荐构建。', 'MSYS2 UCRT64 was not found. Install MSYS2 and try again, or install the recommended build.'), { icon: 'alert', ms: 5200 }),
    });
    renderAll();
  },
  'qemu-default': (el) => {
    const tag = el.dataset.id;
    D().defaultBuild = tag;
    quickTask([`默认 QEMU 改成 ${tag}`, `Default QEMU: ${tag}`], { type: 'qemu', id: 'install' }, [`pvm qemu use ${tag}`], [['切换默认构建', 'Switching the default build', 500, [`default QEMU: ${tag}`]]], () => toast(L(`默认 QEMU 现在是 ${tag}`, `The default QEMU is now ${tag}`)));
    renderAll();
  },
  'qemu-gc': () => {
    quickTask(['清理 QEMU 残留文件', 'Clean up QEMU leftovers'], { type: 'qemu', id: 'install' }, ['pvm qemu gc -y'], [['清理', 'Cleaning up', 800, ['removed staging and trash folders (312 MB)']]], () => toast(L('清理了 312 MB 残留文件', 'Freed 312 MB of leftovers')));
    renderAll();
  },

  /* diagnostics and settings */
  'diag-host': () => {
    const d = D();
    startTask({
      kind: 'task', title: ['检查这台电脑', 'Check this computer'], obj: { type: 'diag', id: 'host' }, cmds: ['pvm doctor'],
      steps: steps([['加速器', 'Accelerator', 400, [`accelerator: ${d.accel}`]], ['QEMU', 'QEMU', 400, [d.builds.length ? `qemu ${d.defaultBuild}: ok` : 'qemu: not installed']], ['守护进程', 'Daemon', 400, [`daemon ${d.ver.daemon}`]], ['Xpra', 'Xpra', 300, ['xpra: ok']], ['磁盘空间', 'Disk space', 300, ['212 GB free']]]),
      onDone() { S.ui.diag = { ...(S.ui.diag || {}), host: doctorItems() }; },
    });
    renderAll();
  },
  'diag-vm': (el) => {
    const v = getVm(S.ui.diagVm) || D().vms[0];
    if (!v) return;
    const audit = el.dataset.id === 'audit';
    const cmd = audit ? `pvm audit ${v.name}` : `pvm check ${v.name}`;
    const st = audit
      ? [['路由', 'Route', 400, [`route: ${vmExit(v)}`]], ['TCP、UDP、ICMP 探测', 'TCP, UDP and ICMP probes', 700, ['all through the exit']], ['DNS 和 IPv6', 'DNS and IPv6', 400, ['dns via exit; ipv6 off']], ['时区和语言', 'Time zone and locale', 300, ['match the exit']]]
      : [['隔离', 'Isolation', 500, ['lan: unreachable']], ['两条出网路径', 'Both egress paths', 800, [`egress: ${vmExit(v)}`]], ['agent', 'Agent', 300, ['agent ok']], ['磁盘', 'Disk', 300, ['ok']]];
    startTask({ kind: 'task', title: [audit ? `审计 ${v.name}` : `检查 ${v.name}`, audit ? `Audit ${v.name}` : `Check ${v.name}`], obj: { type: 'diag', id: 'vm' }, cmds: [cmd], steps: steps(v.state === 'running' || audit ? st : [['读取配置', 'Reading the configuration', 500, [`${v.name} is not running`]]]), onDone() {
      S.ui.diag = { ...(S.ui.diag || {}), vm: vmCheckItems(v, audit), vmCmd: cmd };
    } });
    renderAll();
  },
  'daemon-restart': () => {
    const d = D();
    quickTask(['重启守护进程', 'Restart the daemon'], null, ['pvm daemon restart'], [['停止', 'Stopping', 500, ['daemon stopped']], ['启动', 'Starting', 800, [`daemon ${d.ver.desktop} running`]]], () => {
      d.ver.daemon = d.ver.desktop;
      toast(L(`守护进程已重启，现在是 ${d.ver.daemon}`, `The daemon restarted; it is ${d.ver.daemon} now`));
    });
    renderAll();
  },

  /* the simulated desktop */
  'start-menu': () => toggleStart(),
  'start-open': (el) => { toggleStart(false); openDesk(el.dataset.id); },
  'tbar-pvm': () => { if (S.ui.winHidden) { showWin(); focusMain(); } else hideWin(); },
  'tbar-win': (el) => {
    const w = S.appWins.find((x) => x.id === el.dataset.id);
    if (!w) return;
    const top = Math.max(mainZ, ...S.appWins.filter((x) => !x.min).map((x) => x.z));
    if (w.min) { w.min = false; w.z = ++S.z; } else if (w.z === top) w.min = true; else w.z = ++S.z;
    renderAppWins();
    renderTaskbar();
  },
  tray: (el) => openMenu(el, trayItems(), { above: true, label: L('PVM 托盘菜单', 'PVM tray menu') }),
  'aw-focus': () => {},
  'aw-min': (el) => { const w = S.appWins.find((x) => x.id === el.dataset.id); if (w) { w.min = true; renderAppWins(); renderTaskbar(); } },
  'aw-close': (el) => {
    S.appWins = S.appWins.filter((x) => x.id !== el.dataset.id);
    renderAppWins();
    renderTaskbar();
    renderView();
    renderLauncher();
  },

  /* launch cards */
  'card-close': (el) => {
    const l = getL(el.dataset.id);
    if (!l) return;
    if (l.state === 'ask' || l.state === 'gone') { S.launches = S.launches.filter((x) => x !== l); renderCards(); } else dropCard(l);
  },
  'card-ask-yes': (el) => { const l = getL(el.dataset.id); if (l) proceed(l); },
  'card-cancel': (el) => { const l = getL(el.dataset.id); if (l && l.state === 'run') cancelLaunch(l); },
  'card-show': (el) => {
    const l = getL(el.dataset.id);
    if (!l) return;
    const t = l.stage <= 1 ? l.startTask : l.appTask;
    if (t) showTask(t.id); else { showWin(); goView('apps'); }
  },
  'card-details': (el) => {
    const l = getL(el.dataset.id);
    if (!l) return;
    showWin();
    S.ui.view = 'vm';
    S.ui.vm = l.vm;
    S.ui.vmTab = 'overview';
    S.ui.drawer = !!l.failTask;
    S.ui.openTask = l.failTask || null;
    dropCard(l);
    renderAll();
    focusMain();
  },
  'card-retry': (el) => { const l = getL(el.dataset.id); if (l) proceed(l); },
  'card-rm-shortcut': (el) => {
    const l = getL(el.dataset.id);
    if (!l) return;
    D().shortcuts = D().shortcuts.filter((s) => s.app !== l.app);
    renderDesk();
    S.launches = S.launches.filter((x) => x !== l);
    renderCards();
  },
  'note-close': (el) => { S.notes = (S.notes || []).filter((n) => n.id !== el.dataset.id); renderCards(); },
};
function wsSync(id, push) {
  const w = D().ws.find((x) => x.id === id);
  if (!w) return;
  quickTask([`${push ? '推送' : '拉取'} ${id}`, `${push ? 'Push' : 'Pull'} ${id}`], { type: 'ws', id }, [`pvm workspace ${push ? 'push' : 'pull'} ${id}`],
    [['比较改动', 'Comparing changes', 700, ['3 changed, 1 new']], [push ? '上传' : '下载', push ? 'Uploading' : 'Downloading', 900, ['4 files, 212 KB']]], () => {
      w.last = ['刚刚', 'just now'];
      toast(push ? L(`${id} 的改动已推送到 ${w.vm}`, `Pushed ${id} to ${w.vm}`) : L(`已从 ${w.vm} 拉取 ${id} 的改动`, `Pulled ${id} from ${w.vm}`));
    });
  renderAll();
}

/* ===== change handlers (data-c) ===== */
const CHG = {
  appVm: (el, v) => { S.ui.appVm = v; paintIn('#appResults', appResults()); },
  'port-udp': (el, v) => { (S.ui.portForm || (S.ui.portForm = { h: '', g: '', udp: false })).udp = v; },
  set: (el, v) => {
    const key = el.dataset.key;
    if (el.dataset.scope === 'vmset') { vmSetDraft(getVm(el.dataset.vm)).set[key] = v; renderView(); } else if (el.dataset.scope === 'dlg' && S.dlg) { S.dlg.form.set[key] = v; renderDlg(); }
  },
  'vm-qemu': (el, v) => vmUseQemu(getVm(el.dataset.vm), v),
  'vm-avx': (el, v) => vmAvx(getVm(el.dataset.vm), v),
  defExit: (el, v) => setDefaultExit(v),
  'exit-tz': (el, v) => { const e = getExit(el.dataset.id); e.tz = v; exitSet(e, `--tz ${v}`, [`${e.name} 的时区`, `Time zone of ${e.name}`], () => toast(L(`${e.name} 的时区：${v === 'auto' ? `自动（${e.tzAuto}）` : v}`, `Time zone of ${e.name}: ${v === 'auto' ? `auto (${e.tzAuto})` : v}`))); },
  'exit-locale': (el, v) => { const e = getExit(el.dataset.id); e.locale = v; exitSet(e, `--locale ${v}`, [`${e.name} 的语言区域`, `Locale of ${e.name}`], () => toast(L(`${e.name} 的语言区域：${v === 'auto' ? `自动（${e.localeAuto}）` : v}`, `Locale of ${e.name}: ${v === 'auto' ? `auto (${e.localeAuto})` : v}`))); },
  'test-opt': (el, v) => { testOpt(el.dataset.id)[el.dataset.key] = el.dataset.key === 'conc' ? Number(v) : v; },
  'exit-transport': (el, v) => { const e = getExit(el.dataset.id); e.transport = v; exitSet(e, `--transport ${v}`, [`${e.name} 的传输方式`, `Transport of ${e.name}`], () => toast(L(`${e.name} 改用 ${v === 'auto' ? '自动' : v.toUpperCase()}`, `${e.name} now uses ${v === 'auto' ? 'auto' : v.toUpperCase()}`))); },
  'exit-ipmode': (el, v) => { const e = getExit(el.dataset.id); e.ipMode = v; exitSet(e, `--ip-mode ${v}${v === 'dynamic' ? ` --ip-scope ${e.ipScope}` : ''}`, [`${e.name} 的 IP 漂移保护`, `IP drift protection of ${e.name}`], () => toast(L(`${e.name} 的 IP 漂移保护已更新`, `Updated IP drift protection of ${e.name}`))); },
  'exit-ipscope': (el, v) => { const e = getExit(el.dataset.id); e.ipScope = v; exitSet(e, `--ip-mode dynamic --ip-scope ${v}`, [`${e.name} 的 IP 漂移范围`, `IP drift scope of ${e.name}`], () => toast(L(`${e.name} 的范围已更新`, `Updated the scope of ${e.name}`))); },
  'sub-auto': (el, v) => { const e = getExit(el.dataset.id); e.auto = v; exitSet(e, `--update-every ${v}`, [`${e.name} 的自动更新`, `Auto update of ${e.name}`], () => toast(v === 'off' ? L(`${e.name} 不再自动更新`, `${e.name} no longer updates on its own`) : L(`${e.name} 会自动更新订阅`, `${e.name} updates its subscription on its own`))); },
  rule: (el, v) => {
    const r = rulesDraft().find((x) => x.id === el.dataset.id);
    if (!r) return;
    /* a rule that matches everything has no value */
    if (el.dataset.key === 'type' && (v === 'any' || r.type === 'any')) r.value = '';
    r[el.dataset.key] = v;
    renderView();
  },
  diagVm: (el, v) => { S.ui.diagVm = v; if (S.ui.diag) S.ui.diag.vm = null; renderView(); },
  setting: (el, v) => {
    const key = el.dataset.key;
    D().settings[key] = v;
    if (key === 'explorer') {
      toast(v ? L('资源管理器的右键菜单里加入了“创建 PVM 工作区”', 'Explorer’s menu now has “Create PVM workspace”') : L('资源管理器的右键菜单里不再有“创建 PVM 工作区”', 'Explorer’s menu no longer has “Create PVM workspace”'));
    }
    if (key === 'daemonLogin') {
      quickTask(v ? ['登录时启动守护进程', 'Start the daemon at sign-in'] : ['登录时不启动守护进程', 'Don’t start the daemon at sign-in'], null, [v ? 'pvm daemon install' : 'pvm daemon uninstall'], [['更新登录项', 'Updating the sign-in item', 500, ['ok']]]);
      renderChrome();
    }
  },
  'st-lang': (el, v) => setLang(v),
  'st-theme': (el, v) => setTheme(v),
  'st-ask': (el, v) => { D().settings.ask = v === 'ask'; toast(v === 'ask' ? L('虚拟机没开时会先询问', 'You’ll be asked before a VM starts') : L('虚拟机没开时会直接启动', 'A stopped VM starts without asking')); },
  'st-dvm': (el, v) => setDefaultVm(v || null),
  dlg: (el, v) => { const d = S.dlg; if (!d) return; if (el.type === 'radio' && !el.checked) return; d.form[el.dataset.key] = v; renderDlg(); },
  'dlg-sel': (el, v) => { const d = S.dlg; if (!d) return; d.form.sel[el.dataset.key] = v; renderDlg(); },
};

/* ===== events ===== */
let pointerIsDown = false;
let flushWanted = false;
let skipClick = null;
let drag = null;
function flushView() { if (viewPending && !typingIn($('#view'))) renderView(); }

document.addEventListener('click', (e) => {
  const mi = e.target.closest('.menu [role="menuitem"]');
  if (mi) { menuActivate(mi); return; }
  const el = e.target.closest('[data-a]');
  if (!el) {
    if (e.target.id === 'launcher') toggleLauncher(false);
    return;
  }
  if (skipClick === el) { skipClick = null; return; }
  if (el.disabled || el.getAttribute('aria-disabled') === 'true') return;
  if (el.type === 'submit') return;
  const a = el.dataset.a;
  if (a === 'desk-sel') { selectDesk(el.dataset.id); if (e.detail === 2) openDesk(el.dataset.id); return; }
  const fn = ACT[a];
  if (!fn) return;
  const inWin = $('#win').contains(el);
  fn(el, e);
  if (inWin && !document.contains(el) && !S.dlg && !S.menu) {
    const act = document.activeElement;
    if (!act || act === document.body) focusMain();
  }
});
document.addEventListener('submit', (e) => e.preventDefault());
document.addEventListener('input', (e) => {
  const el = e.target;
  const k = el.dataset && el.dataset.i;
  if (!k) return;
  const val = el.value;
  if (k === 'appQ') { S.ui.appQ = val; paintIn('#appResults', appResults()); } else if (k === 'plQ') { S.ui.plQ = val; paintIn('#pluginGrid', pluginCards(pluginShown())); } else if (k === 'launchQ') { S.ui.launchQ = val; paintIn('#launchResults', launchResults()); } else if (k === 'nodeQ') {
    S.ui.nodeQ = val;
    const ex = getExit(S.ui.exitSel);
    if (ex && ex.nodes) paintIn('#nodeList', nodeRows(ex));
  } else if (k === 'port-h' || k === 'port-g') {
    const f = S.ui.portForm || (S.ui.portForm = { h: '', g: '', udp: false });
    f[k === 'port-h' ? 'h' : 'g'] = val.trim();
    const pe = $('#port-err');
    if (pe) pe.textContent = '';
  } else if (k === 'rule') {
    const dr = S.ui.rulesDrafts[ruleScope()];
    const r = dr && dr.find((x) => x.id === el.dataset.id);
    if (r) { r[el.dataset.key] = val.trim(); refreshRulesMeta(); }
  } else if (k === 'dlg') {
    const d = S.dlg;
    if (!d) return;
    const key = el.dataset.key;
    d.form[key] = el.dataset.num ? Number(val) : val;
    if (el.type === 'range') {
      const o = $(`#rs-${key}-o`);
      if (o) o.textContent = `${d.form[key]}${key === 'cpus' ? '' : ' GB'}`;
      return;
    }
    const spec = DLG[d.kind];
    if (spec.onInput) spec.onInput(d, key); else rerenderDlgKeepCaret();
  } else if (k === 'dlg-nodeq') {
    if (!S.dlg) return;
    S.dlg.form.nodeQ = val;
    rerenderDlgKeepCaret();
  }
});
document.addEventListener('change', (e) => {
  const el = e.target;
  if (el.dataset && el.dataset.i === 'dlg' && el.type === 'range') { renderDlg(); return; }
  const c = el.dataset && el.dataset.c;
  if (!c || !CHG[c]) return;
  CHG[c](el, el.type === 'checkbox' ? el.checked : el.value);
});
document.addEventListener('toggle', (e) => {
  const el = e.target;
  if (el.dataset && el.dataset.fold) S.ui[el.dataset.fold] = el.open;
}, true);
document.addEventListener('focusout', (e) => {
  if (!viewPending || !$('#view').contains(e.target)) return;
  if (pointerIsDown) flushWanted = true; else window.setTimeout(flushView, 0);
});
document.addEventListener('pointerdown', (e) => {
  pointerIsDown = true;
  skipClick = null;
  const t = e.target;
  if (S.menu && !t.closest('.menu')) {
    const anc = S.menu.anchor;
    if (anc && anc.contains(t)) skipClick = anc;
    closeMenus();
  }
  if (S.ui.start && !t.closest('#startMenu') && !t.closest('[data-a="start-menu"]')) toggleStart(false);
  if (S.ui.launcher && !t.closest('#launcher') && !t.closest('[data-a="launcher"]') && !t.closest('#dlg') && !t.closest('.menu')) toggleLauncher(false, false);
  const w = t.closest('.appwin, #win');
  if (w) raise(w);
  /* rules and group members drag only from the grip */
  const grip = t.closest('#ruleBody .grip, #memberList .grip');
  if (grip) grip.closest('tr, li').setAttribute('draggable', 'true');
  /* move an app window by its title bar */
  const bar = t.closest('.appwin-bar');
  if (bar && !t.closest('button') && e.button === 0) {
    const sec = bar.closest('.appwin');
    const win = S.appWins.find((x) => `aw-${x.id}` === sec.id);
    if (!win) return;
    const sx = e.clientX;
    const sy = e.clientY;
    const ox = win.x;
    const oy = win.y;
    try { bar.setPointerCapture(e.pointerId); } catch (err) { /* ignore */ }
    const move = (ev) => {
      win.x = Math.max(0, ox + ev.clientX - sx);
      win.y = Math.max(0, oy + ev.clientY - sy);
      sec.style.left = `${win.x}px`;
      sec.style.top = `${win.y}px`;
    };
    const up = () => { bar.removeEventListener('pointermove', move); bar.removeEventListener('pointerup', up); bar.removeEventListener('pointercancel', up); };
    bar.addEventListener('pointermove', move);
    bar.addEventListener('pointerup', up);
    bar.addEventListener('pointercancel', up);
  }
}, true);
document.addEventListener('pointerup', () => {
  pointerIsDown = false;
  $$('#ruleBody tr[draggable], #memberList li[draggable]').forEach((row) => { if (!drag) row.removeAttribute('draggable'); });
  if (flushWanted) { flushWanted = false; window.setTimeout(flushView, 0); }
}, true);

/* drag and drop: tiles (favorites, all apps), rules and the members of an exit group */
function clearDrop() { $$('.drop-before, .drop-after').forEach((x) => x.classList.remove('drop-before', 'drop-after')); }
function endDrag() {
  if (drag && drag.el) drag.el.classList.remove('dragging');
  $$('#ruleBody tr[draggable], #memberList li[draggable]').forEach((row) => row.removeAttribute('draggable'));
  clearDrop();
  drag = null;
}
document.addEventListener('dragstart', (e) => {
  const t = e.target;
  if (!t.closest) return;
  const tile = t.closest('.tile[draggable="true"]');
  const row = t.closest('#ruleBody tr[draggable="true"]');
  const member = t.closest('#memberList li[draggable="true"]');
  if (tile) drag = { kind: 'tile', list: tile.dataset.list, id: tile.dataset.app, el: tile };
  else if (row) drag = { kind: 'rule', id: row.dataset.rule, el: row };
  else if (member) drag = { kind: 'member', id: member.dataset.member, el: member };
  else return;
  drag.el.classList.add('dragging');
  e.dataTransfer.effectAllowed = 'move';
  try { e.dataTransfer.setData('text/plain', drag.id); } catch (err) { /* ignore */ }
});
document.addEventListener('dragover', (e) => {
  if (!drag || !e.target.closest) return;
  const over = drag.kind === 'tile' ? e.target.closest(`.tile[data-list="${drag.list}"]`) : drag.kind === 'member' ? e.target.closest('#memberList li') : e.target.closest('#ruleBody tr[data-rule]');
  if (!over) { clearDrop(); drag.over = null; return; }
  e.preventDefault();
  e.dataTransfer.dropEffect = 'move';
  if (over === drag.el) { clearDrop(); drag.over = null; return; }
  const r = over.getBoundingClientRect();
  const before = drag.kind === 'tile' ? e.clientX < r.left + r.width / 2 : e.clientY < r.top + r.height / 2;
  if (drag.over !== over || drag.before !== before) {
    clearDrop();
    over.classList.add(before ? 'drop-before' : 'drop-after');
    drag.over = over;
    drag.before = before;
  }
});
document.addEventListener('drop', (e) => {
  if (!drag) return;
  e.preventDefault();
  if (drag.kind === 'member') {
    const f = S.dlg && S.dlg.form;
    const to = f && drag.over ? moveIn(f.members, drag.id, drag.over.dataset.member, drag.before) : -1;
    if (to >= 0) announce(L(`${drag.id} 移到第 ${to + 1} 位`, `${drag.id} moved to position ${to + 1}`));
    endDrag();
    if (S.dlg) renderDlg();
    return;
  }
  if (drag.over) {
    if (drag.kind === 'tile') {
      const arr = drag.list === 'favs' ? D().favs : D().order;
      const to = moveIn(arr, drag.id, drag.over.dataset.app, drag.before);
      if (to >= 0) announce(L(`${appName(drag.id)} 移到第 ${to + 1} 位`, `${appName(drag.id)} moved to position ${to + 1}`));
    } else {
      const scope = ruleScope();
      const dr = rulesDraft(scope);
      const ids = dr.map((r) => r.id);
      const to = moveIn(ids, drag.id, drag.over.dataset.rule, drag.before);
      if (to >= 0) {
        S.ui.rulesDrafts[scope] = ids.map((id) => dr.find((r) => r.id === id));
        announce(L(`已移到第 ${to + 1} 条`, `Moved to position ${to + 1}`));
      }
    }
  }
  endDrag();
  renderView();
});
document.addEventListener('dragend', () => endDrag());

/* context menus */
document.addEventListener('contextmenu', (e) => {
  const t = e.target;
  if (!t.closest || t.closest('#dlg') || t.closest('input, textarea')) return;
  let items = null;
  const tile = t.closest('.tile');
  const desk = t.closest('#deskIcons .desk-icon');
  const tray = t.closest('[data-a="tray"]');
  const vmBox = t.closest('.vmrow, .vm-cards .card');
  const exitIt = t.closest('.exit-item[data-id]');
  if (tile) { const b = tile.querySelector('.tile-btn'); items = appMenuItems(tile.dataset.app, b ? b.dataset.src : 'page'); } else if (desk) { selectDesk(desk.dataset.id); items = deskMenuItems(desk.dataset.id); } else if (tray) items = trayItems();
  else if (vmBox) { const n = vmBox.querySelector('[data-a="vm-open"]'); if (n) items = vmMenuItems(n.dataset.vm); } else if (exitIt && getExit(exitIt.dataset.id)) items = exitMenuItems(exitIt.dataset.id);
  else if (exitIt && getGroup(exitIt.dataset.id)) items = groupMenuItems(exitIt.dataset.id);
  else if (exitIt && getRuleGroup(exitIt.dataset.id)) items = ruleGroupMenuItems(exitIt.dataset.id);
  if (!items) return;
  e.preventDefault();
  let x = e.clientX;
  let y = e.clientY;
  if (!x && !y) { const r = t.getBoundingClientRect(); x = r.left + 8; y = r.bottom; }
  openMenu(t, items, { point: { x, y } });
});

/* keyboard */
function menuKey(e) {
  const m = e.target.closest('.menu');
  const items = $$('[role="menuitem"]:not([aria-disabled="true"])', m);
  const i = items.indexOf(e.target);
  const isSub = !!(S.menu.sub && S.menu.sub.el === m);
  const k = e.key;
  if (k === 'ArrowDown' || k === 'ArrowUp' || k === 'Home' || k === 'End') {
    e.preventDefault();
    if (!items.length) return;
    const j = k === 'ArrowDown' ? (i + 1) % items.length : k === 'ArrowUp' ? (i - 1 + items.length) % items.length : k === 'Home' ? 0 : items.length - 1;
    items[j].focus();
    if (!isSub) closeSub();
  } else if (k === 'ArrowRight' && !isSub && e.target.getAttribute('aria-haspopup')) {
    e.preventDefault();
    const sm = openSub(e.target);
    const f = sm && sm.querySelector('[role="menuitem"]:not([aria-disabled="true"])');
    if (f) f.focus();
  } else if ((k === 'ArrowLeft' || k === 'Escape') && isSub) {
    e.preventDefault();
    const p = S.menu.sub.parent;
    closeSub();
    p.focus();
  } else if (k === 'Escape' || k === 'Tab') {
    e.preventDefault();
    closeMenus(true);
  }
}
document.addEventListener('keydown', (e) => {
  const t = e.target;
  if (S.menu && t.closest && t.closest('.menu')) { menuKey(e); return; }
  if (e.key === 'Escape') {
    if (S.menu) { e.preventDefault(); closeMenus(true); return; }
    if (S.dlg) return;
    if (S.ui.start) { e.preventDefault(); toggleStart(false, true); return; }
    if (S.ui.launcher) { e.preventDefault(); toggleLauncher(false); return; }
    if (S.ui.drawer && t.closest && t.closest('#drawer')) { e.preventDefault(); toggleDrawer(false); return; }
    return;
  }
  /* Enter in a dialog field confirms, like a form */
  if (e.key === 'Enter' && S.dlg && t.closest && t.closest('#dlg') && t.tagName === 'INPUT' && !['checkbox', 'radio', 'range', 'button'].includes(t.type)) {
    const ok = $('#dlg .dlg-foot .btn--primary:not([disabled])');
    if (ok) { e.preventDefault(); ok.click(); }
    return;
  }
  /* VM detail tabs */
  if (t.getAttribute && t.getAttribute('role') === 'tab' && ['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) {
    const tabs = $$('.tabs [role="tab"]');
    const i = tabs.indexOf(t);
    const j = e.key === 'ArrowRight' ? (i + 1) % tabs.length : e.key === 'ArrowLeft' ? (i - 1 + tabs.length) % tabs.length : e.key === 'Home' ? 0 : tabs.length - 1;
    e.preventDefault();
    S.ui.vmTab = tabs[j].dataset.id;
    renderView();
    const nt = $(`#tab-${S.ui.vmTab}`);
    if (nt) nt.focus();
    return;
  }
  /* desktop icons: Enter opens, arrows move */
  if (t.classList && t.classList.contains('desk-icon') && t.closest('#deskIcons')) {
    if (e.key === 'Enter') { e.preventDefault(); selectDesk(t.dataset.id); openDesk(t.dataset.id); return; }
    const icons = $$('#deskIcons .desk-icon');
    const i = icons.indexOf(t);
    const d = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    if (d && icons[i + d]) { e.preventDefault(); icons[i + d].focus(); selectDesk(icons[i + d].dataset.id); }
    return;
  }
  /* reorder tiles with Alt+arrows */
  if (e.altKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight') && t.classList && t.classList.contains('tile-btn') && t.dataset.list) {
    const arr = t.dataset.list === 'favs' ? D().favs : D().order;
    const shown = t.dataset.list === 'favs' ? D().favs.filter((x) => appIds().includes(x)) : appIds();
    const id = t.dataset.app;
    const i = shown.indexOf(id);
    const j = i + (e.key === 'ArrowRight' ? 1 : -1);
    if (i < 0 || j < 0 || j >= shown.length) return;
    e.preventDefault();
    moveIn(arr, id, shown[j], e.key === 'ArrowLeft');
    renderView();
    announce(L(`${appName(id)} 移到第 ${j + 1} 位`, `${appName(id)} moved to position ${j + 1}`));
  }
});
document.addEventListener('mouseover', (e) => {
  if (!S.menu) return;
  const mi = e.target.closest && e.target.closest('.menu [role="menuitem"]');
  if (!mi || Number(mi.dataset.level) !== 0) return;
  const it = S.menu.items[Number(mi.dataset.mi)];
  if (it && it.sub) { if (!S.menu.sub || S.menu.sub.parent !== mi) openSub(mi); } else closeSub();
});

/* ===== startup ===== */
function init() {
  const lang = load('lang');
  if (lang === 'en' || lang === 'zh') LANG = lang;
  document.documentElement.lang = LANG === 'zh' ? 'zh-CN' : 'en';
  const th = load('theme');
  if (th === 'light' || th === 'dark') document.documentElement.setAttribute('data-pvm', th);
  S.d = freshData('normal');
  S.d.settings.theme = th === 'light' || th === 'dark' ? th : 'system';
  S.notes = [];
  staticLabels();
  renderProto();
  renderAll();
  $('#dlg').addEventListener('cancel', (e) => { e.preventDefault(); closeDlg(); });
  window.addEventListener('resize', () => { positionDlg(); closeMenus(); });
  if (window.ResizeObserver) new ResizeObserver(() => positionDlg()).observe($('#win'));
  const mq = window.matchMedia('(prefers-color-scheme: dark)');
  if (mq.addEventListener) mq.addEventListener('change', renderProto);
  new MutationObserver(renderProto).observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  window.setInterval(() => { const c = $('#taskbar .clock'); if (c) c.innerHTML = clockText(); }, 30000);
  window.setInterval(() => {
    D().vms.forEach((v) => { if (v.state === 'running') v.up += 1; });
    if (S.ui.view === 'vms' || S.ui.view === 'vm') renderView();
  }, 60000);
}
init();
