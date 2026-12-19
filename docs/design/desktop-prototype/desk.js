/* ===== the simulated Windows desktop around the window ===== */
/* a folder on the desktop, for Explorer's "Create PVM workspace" */
const DESK_FOLDER = 'D:\\work\\Site Notes';
function deskItems(where) {
  const d = D();
  const sc = d.shortcuts.filter((s) => (where === 'start' ? s.start : s.desk));
  const items = [{ id: 'pvm', name: 'PVM Desktop', pvm: true }].concat(sc.map((s) => ({ id: s.id, name: s.name, app: s.app })));
  return where === 'start' ? items : items.concat({ id: 'folder', name: 'Site Notes', folder: true });
}
function deskIconHtml(it, a) {
  const pid = it.app ? it.app.split('/')[1] : '';
  const icon = it.pvm ? pvmMark() : it.folder ? `<span class="desk-folder" aria-hidden="true">${ic('folder')}</span>` : appIcon(pid, '', '<span class="scut">p</span>');
  const title = it.app ? `pvm-desktop.exe --launch ${it.app}` : it.folder ? DESK_FOLDER : 'PVM Desktop';
  return `<button type="button" class="desk-icon" ${a === 'desk-sel' ? `role="option" aria-selected="${S.ui.deskSel === it.id}"` : ''} data-a="${a}" data-id="${esc(it.id)}" title="${esc(title)}">${icon}<span class="nm">${esc(it.name)}</span></button>`;
}
function renderDesk() {
  const box = $('#deskIcons');
  box.setAttribute('aria-label', L('桌面快捷方式（双击打开）', 'Desktop shortcuts (double-click to open)'));
  paint(box, deskItems('desk').map((it) => deskIconHtml(it, 'desk-sel')).join('') + `<span class="desk-hint" aria-hidden="true">${L('双击打开', 'Double-click to open')}</span>`);
  renderStart();
}
function renderStart() {
  const el = $('#startMenu');
  el.hidden = !S.ui.start;
  el.setAttribute('aria-label', L('开始菜单', 'Start menu'));
  if (!S.ui.start) { el.innerHTML = ''; return; }
  paint(el, `<h2>${L('已固定', 'Pinned')}</h2><div class="start-grid">${deskItems('start').map((it) => deskIconHtml(it, 'start-open')).join('')}</div>
    <p class="hint" style="margin:12px 0 0">${L('模拟的开始菜单。用“添加到开始菜单”加的快捷方式会出现在这里。', 'A simulated Start menu. Shortcuts added with “Add to the Start menu” show up here.')}</p>`);
}
function clockText() {
  const n = new Date();
  const p = (x) => String(x).padStart(2, '0');
  return `${p(n.getHours())}:${p(n.getMinutes())}<br>${n.getFullYear()}/${n.getMonth() + 1}/${n.getDate()}`;
}
function renderTaskbar() {
  const shown = !S.ui.winHidden;
  const n = runningTasks().length;
  paint($('#taskbar'), `
    <button type="button" class="tbar-btn tbar-start" data-a="start-menu" aria-expanded="${!!S.ui.start}" aria-controls="startMenu" aria-label="${L('开始', 'Start')}" title="${L('开始', 'Start')}">${ic('start', 'ic--lg')}</button>
    <div class="tbar-apps">
      <button type="button" class="tbar-btn ${shown ? 'open active' : ''}" data-a="tbar-pvm" aria-pressed="${shown}" title="PVM Desktop">${pvmMark('pvm-mark--sm')}<span class="lbl">PVM Desktop</span></button>
      ${S.appWins.map((w) => { const pid = w.app.split('/')[1]; return `<button type="button" class="tbar-btn open ${w.min ? '' : 'active'}" data-a="tbar-win" data-id="${w.id}" title="${esc(prog(pid).name)} (${esc(appVm(w.app))})">${appIcon(pid, 'appicon--xs')}<span class="lbl">${esc(prog(pid).name)} (${esc(appVm(w.app))})</span></button>`; }).join('')}
    </div>
    <div class="tray">
      <button type="button" class="tbar-btn" data-a="tray" aria-haspopup="menu" aria-label="${L('PVM 托盘图标', 'PVM tray icon')}${n ? L(`，${n} 个任务在运行`, `, ${n} tasks running`) : ''}" title="PVM">${pvmMark('pvm-mark--xs')}${n ? '<span class="dot dot--busy" style="position:absolute;top:7px;right:6px;width:7px;height:7px"></span>' : ''}</button>
      <div class="clock" aria-hidden="true">${clockText()}</div>
    </div>`);
}

/* ===== launch cards ===== */
function launchPct(l) {
  if (l.state === 'done') return 1;
  if (l.direct) return l.appTask ? l.appTask.pct : 0;
  if (l.stage <= 1) return (l.startTask ? l.startTask.pct : 0) * 0.72;
  return 0.72 + 0.28 * (l.appTask ? l.appTask.pct : 0);
}
function paintLaunches() {
  S.launches.forEach((l) => {
    if (l.state !== 'run') return;
    const w = `${Math.round(launchPct(l) * 100)}%`;
    $$(`[data-lp="${l.id}"]`).forEach((el) => { el.style.width = w; });
  });
}
const launchBar = (l, cls = '') => `<div class="progress ${cls}" role="progressbar" aria-label="${esc(L(`打开 ${prog(l.prog).name} 的进度`, `Opening ${prog(l.prog).name}`))}"><i data-lp="${l.id}" style="width:${Math.round(launchPct(l) * 100)}%"></i></div>`;
function cardHtml(l) {
  const p = prog(l.prog);
  const t = l.stage <= 1 ? l.startTask : l.appTask;
  let msg = '';
  let sub = '';
  let acts = '';
  let badge = '';
  let bar = '';
  const b = (label, a, cls = '') => `<button type="button" class="btn btn--sm ${cls}" data-a="${a}" data-id="${l.id}">${label}</button>`;
  if (l.state === 'ask') {
    msg = L(`${esc(l.vm)} 没有运行。先启动它，再打开 ${esc(p.name)}？`, `${esc(l.vm)} isn’t running. Start it and open ${esc(p.name)}?`);
    sub = L('启动通常要十几秒。可以在设置里改成不询问。', 'Starting usually takes a few seconds. You can stop asking in Settings.');
    acts = b(L('取消', 'Cancel'), 'card-close', 'btn--ghost') + b(L(`启动 ${esc(l.vm)} 并打开`, `Start ${esc(l.vm)} and open`), 'card-ask-yes', 'btn--primary');
  } else if (l.state === 'run') {
    if (l.stage <= 1) {
      msg = L(`正在启动虚拟机 ${esc(l.vm)}…`, `Starting VM ${esc(l.vm)}…`);
      sub = t && t.steps[t.i] ? `<span data-ts="${t.id}">${esc(P(t.steps[t.i].label))}</span>` : (getVm(l.vm).state === 'stopping' ? L('等它先停下来', 'Waiting for it to stop first') : '');
    } else if (l.stage === 2) msg = L(`正在打开 ${esc(p.name)}…`, `Opening ${esc(p.name)}…`);
    else msg = L('正在连接窗口…', 'Connecting the window…');
    if (l.stage >= 2) sub = `<code>${esc(l.cmd || appCmd(l.vm, l.prog))}</code>`;
    bar = launchBar(l);
    acts = b(L('取消', 'Cancel'), 'card-cancel', 'btn--ghost') + b(L('在 PVM Desktop 中显示', 'Show in PVM Desktop'), 'card-show');
  } else if (l.state === 'fail') {
    msg = esc(P(l.err));
    sub = L('虚拟机没有启动，程序也没有打开。', 'The VM didn’t start and the program didn’t open.');
    badge = `<span class="badge-err" aria-hidden="true">${ic('cross')}</span>`;
    bar = '<div class="progress progress--fail"><i style="width:100%"></i></div>';
    acts = b(L('关闭', 'Close'), 'card-close', 'btn--ghost') + b(L('查看详情', 'Details'), 'card-details') + b(L('重试', 'Retry'), 'card-retry', 'btn--primary');
  } else if (l.state === 'gone') {
    msg = L(`找不到这个程序：${esc(l.vm)} 里已经没有 ${esc(p.name)}。`, `${esc(p.name)} is no longer in ${esc(l.vm)}.`);
    badge = `<span class="badge-err" aria-hidden="true">${ic('cross')}</span>`;
    acts = b(L('删除这个快捷方式', 'Delete this shortcut'), 'card-rm-shortcut', 'btn--ghost') + b(L('关闭', 'Close'), 'card-close');
  } else if (l.state === 'done') {
    msg = L(`${esc(p.name)} 已打开`, `${esc(p.name)} is open`);
    badge = `<span class="badge-ok" aria-hidden="true">${ic('check')}</span>`;
    bar = '<div class="progress progress--ok"><i style="width:100%"></i></div>';
  } else if (l.state === 'cancel') {
    msg = L(`已取消打开 ${esc(p.name)}。`, `Opening ${esc(p.name)} was cancelled.`);
    sub = l.stage <= 1 ? L(`${esc(l.vm)} 会继续启动，不会被关掉。`, `${esc(l.vm)} keeps starting; it isn’t shut down.`) : L(`${esc(l.vm)} 继续运行。`, `${esc(l.vm)} keeps running.`);
    acts = b(L('关闭', 'Close'), 'card-close', 'btn--ghost');
  }
  return `<div class="lcard" id="card-${l.id}" aria-label="${esc(p.name)} · ${esc(l.vm)}">
    <div class="lcard-top"><span style="position:relative">${appIcon(l.prog)}${badge}</span><div class="grow"><div class="ttl">${esc(p.name)} · ${esc(l.vm)}</div><div class="msg ${l.state === 'fail' || l.state === 'gone' ? 'err' : ''}">${msg}</div><div class="subst">${sub}</div></div></div>
    ${bar}
    ${acts ? `<div class="acts">${acts}</div>` : ''}
  </div>`;
}
let noteSeq = 0;
function renderCards() {
  const box = $('#lcards');
  const notes = (S.notes || []).map((n) => `<div class="lcard" id="note-${n.id}" style="min-height:0"><div class="lcard-top">${pvmMark()}<div class="grow"><div class="ttl">PVM Desktop</div><div class="msg">${esc(n.text)}</div></div></div><div class="acts"><button type="button" class="btn btn--sm btn--ghost" data-a="note-close" data-id="${n.id}">${L('知道了', 'OK')}</button></div></div>`).join('');
  paint(box, S.launches.filter((l) => l.card).map(cardHtml).join('') + notes);
}
function renderCard(l) {
  const el = $(`#card-${l.id}`);
  if (!el || !l.card) { renderCards(); renderView(); return; }
  const a = document.activeElement;
  const had = a && el.contains(a) ? focusKey(a) : null;
  el.outerHTML = cardHtml(l);
  if (had) { const f = findKey($(`#card-${l.id}`), had); if (f) f.focus({ preventScroll: true }); }
  renderView();
}
function deskNote(text) {
  S.notes = S.notes || [];
  const n = { id: `n${++noteSeq}`, text };
  S.notes.push(n);
  renderCards();
  window.setTimeout(() => { S.notes = S.notes.filter((x) => x !== n); renderCards(); }, 5200);
}

/* ===== fake app windows ===== */
function renderAppWins() {
  paint($('#appWins'), S.appWins.map((w) => {
    const pid = w.app.split('/')[1];
    const p = prog(pid);
    const vmn = appVm(w.app);
    return `<section class="appwin" id="aw-${w.id}" ${w.min ? 'hidden' : ''} style="left:${w.x}px;top:${w.y}px;z-index:${w.z}" aria-label="${esc(p.name)} (${esc(vmn)})" data-a="aw-focus" data-id="${w.id}">
      <div class="appwin-bar">${appIcon(pid, 'appicon--xs')}<span class="grow">${esc(p.name)} — ${esc(vmn)}</span><span class="chip chip--line" title="${L('窗口来自虚拟机，经 Xpra 显示', 'The window comes from the VM through Xpra')}">pvm · Xpra</span>
        <button type="button" class="tb-btn" data-a="aw-min" data-id="${w.id}" aria-label="${L('最小化', 'Minimize')}">${ic('minus')}</button>
        <button type="button" class="tb-btn win-close" data-a="aw-close" data-id="${w.id}" aria-label="${esc(L(`关闭 ${p.name}`, `Close ${p.name}`))}">${ic('cross')}</button></div>
      <div class="appwin-body"><div class="appwin-side"><div class="skel w80"></div><div class="skel w60"></div><div class="skel w90"></div><div class="skel w40"></div><div class="skel w60"></div></div>
        <div class="appwin-main">${appIcon(pid, 'appicon--lg')}<div class="skel w60"></div><div class="skel w90"></div><div class="skel w80"></div><div class="skel w40"></div>
        <p class="appwin-note">${L(`模拟的 ${esc(p.name)} 窗口，来自 ${esc(vmn)}。关掉它不会关掉虚拟机。`, `A simulated ${esc(p.name)} window from ${esc(vmn)}. Closing it doesn’t stop the VM.`)}</p></div></div>
    </section>`;
  }).join(''));
}
