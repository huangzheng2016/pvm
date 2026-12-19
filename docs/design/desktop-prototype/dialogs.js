/* ===== dialogs ===== */
function openDlg(kind, args = {}) {
  const spec = DLG[kind];
  if (!spec) return;
  closeMenus();
  const dlg = $('#dlg');
  S.dlg = { kind, args, form: {}, step: 0, openerKey: focusKey(document.activeElement), live: !!spec.live };
  if (spec.init) spec.init(S.dlg);
  renderDlg();
  if (!dlg.open) dlg.showModal();
  positionDlg();
  $('#win').classList.add('win--scrim');
  /* destructive confirms start on Cancel, so Enter never deletes by accident */
  const first = dlg.querySelector('[data-autofocus]') || dlg.querySelector('.dlg-body input:not([type=hidden]):not([disabled]), .dlg-body select, .dlg-body textarea') || dlg.querySelector('.dlg-foot .btn--primary:not([disabled])') || dlg.querySelector('.dlg-foot [data-a="dlg-close"]');
  if (first) first.focus();
}
function renderDlg() {
  const d = S.dlg;
  if (!d) return;
  const r = DLG[d.kind].render(d);
  const dlg = $('#dlg');
  dlg.className = `dlg ${r.size ? `dlg--${r.size}` : ''}`;
  paint(dlg, `<div class="dlg-head">${r.icon ? `<span class="ic-wrap ${r.danger ? 'ic-wrap--danger' : ''}">${ic(r.icon, 'ic--lg')}</span>` : ''}<h2 id="dlgTitle">${r.title}</h2><button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="dlg-close" aria-label="${L('关闭', 'Close')}">${ic('cross')}</button></div>
    <div class="dlg-body">${r.body}</div>
    <div class="dlg-foot">${r.foot}</div>`);
}
function positionDlg() {
  const dlg = $('#dlg');
  if (!dlg.open) return;
  const w = $('#win').getBoundingClientRect();
  const dw = dlg.offsetWidth;
  const dh = dlg.offsetHeight;
  let cx = window.innerWidth / 2;
  let cy = window.innerHeight / 2;
  if (!S.ui.winHidden && w.width > 0) {
    cx = w.left + w.width / 2;
    cy = Math.max(w.top, 0) + Math.min(w.height, window.innerHeight - Math.max(w.top, 0)) / 2;
  }
  cx = Math.min(Math.max(cx, dw / 2 + 16), window.innerWidth - dw / 2 - 16);
  cy = Math.min(Math.max(cy, dh / 2 + 16), window.innerHeight - dh / 2 - 16);
  dlg.style.setProperty('--dx', `${Math.round(cx)}px`);
  dlg.style.setProperty('--dy', `${Math.round(cy)}px`);
}
function closeDlg() {
  const dlg = $('#dlg');
  const key = S.dlg ? S.dlg.openerKey : null;
  S.dlg = null;
  if (dlg.open) dlg.close();
  dlg.innerHTML = '';
  $('#win').classList.remove('win--scrim');
  const el = key ? findKey(document, key) : null;
  if (el && el.offsetParent !== null) el.focus();
  else if (!S.ui.winHidden) $('#main').focus();
}
const dlgBtn = (label, a, cls = '', extra = '') => `<button type="button" class="btn ${cls}" data-a="${a}" ${extra}>${label}</button>`;
const cancelBtn = () => dlgBtn(L('取消', 'Cancel'), 'dlg-close', 'btn--ghost');
const fld = (key, label, val, o = {}) => `<div class="field"><label for="f-${key}">${label}</label><input id="f-${key}" class="input ${o.mono ? 'input--mono' : ''}" ${o.type ? `type="${o.type}"` : ''} data-i="dlg" data-key="${key}" data-k="dlg-${key}" value="${esc(val ?? '')}" ${o.ph ? `placeholder="${esc(o.ph)}"` : ''} autocomplete="off" spellcheck="false" ${o.auto ? 'data-autofocus' : ''} ${o.desc ? `aria-describedby="f-${key}-h"` : ''}>${o.hint ? `<span class="hint" id="f-${key}-h">${o.hint}</span>` : ''}<span class="err" id="f-${key}-e" role="alert"></span></div>`;
/* pruneList is what pvm image prune removes that the app knows of: the golden
   versions that are not the newest of their image and that no VM uses */
const pruneList = () => D().images.flatMap((i) => i.golden.slice(1).filter((g) => !imgUsers(i, g).length).map((g) => [i, g]));
function confirmDlg(o) {
  return {
    render: (d) => ({ title: o.title(d), icon: o.icon || 'trash', danger: o.danger !== false, size: 'narrow', body: o.body(d), foot: cancelBtn() + dlgBtn(o.ok(d), 'dlg-ok', o.danger === false ? 'btn--primary' : 'btn--danger') }),
    ok: o.run,
    init: o.init,
  };
}
function quickTask(title, obj, cmds, st, onDone, kind) {
  return startTask({ kind: kind || 'task', title, obj, cmds, steps: steps(st), onDone });
}
/* dropVm forgets a deleted VM, with its programs' places in the app */
function dropVm(name) {
  const dd = D();
  dd.vms = dd.vms.filter((v) => v.name !== name);
  const gone = (id) => appVm(id) === name;
  dd.order = dd.order.filter((id) => !gone(id));
  dd.favs = dd.favs.filter((id) => !gone(id));
  dd.recent = dd.recent.filter((id) => !gone(id));
  dd.shortcuts = dd.shortcuts.filter((s) => !gone(s.app));
  S.appWins = S.appWins.filter((w) => !gone(w.app));
  if (dd.defaultVm === name) dd.defaultVm = null;
}
/* rmExitCmds is what deleting an exit runs: its users move first, the rules
   of rule groups as saving the group does */
function rmExitCmds(e, to) {
  const dd = D();
  const cmds = [];
  if (dd.defaultExit === e.name) cmds.push(`pvm route default --via ${to}`);
  dd.vms.filter((v) => v.route === e.name).forEach((v) => cmds.push(`pvm route ${v.name} --via ${to}`));
  dd.ruleGroups.forEach((rg) => cmds.push(...ruleDiffCmds(rg.rules, movedRules(rg.rules, e.name, to), rg.name)));
  cmds.push(`pvm exit rm ${e.name}`);
  return cmds;
}
/* directNote warns that moving to direct sends that traffic out of this host */
const directNote = (to) => (to === 'direct' ? notice('warn', 'warning', L('选直连时，这些流量会从这台电脑的网络直接出去，不再经过出口。', 'With direct, this traffic leaves through this computer’s network instead of an exit.')) : '');
/* legacyRefusal is why pvm does not delete what a legacy rule still names */
const legacyRefusal = (u) => notice('warn', 'alert', L(`旧的全局规则仍把流量发往它：${esc(u.legacy.map((r) => r.value).join('、'))}。还有旧规则指向它时，pvm 不会删除它；请先清除旧规则。`, `Legacy global rules send traffic to it: ${esc(u.legacy.map((r) => r.value).join(', '))}. pvm does not delete what a legacy rule still names; clear the legacy rules first.`), btn(L('查看旧的全局规则', 'Show the legacy rules'), 'open-legacy', { cls: 'btn--sm' }));
function exitNameError(n) {
  if (!n) return L('起个名字。', 'Give it a name.');
  if (!/^[a-z][a-z0-9-]{0,30}$/.test(n)) return L('只能用小写字母、数字和连字符，以字母开头。', 'Lowercase letters, digits and hyphens, starting with a letter.');
  if (getExit(n) || n === 'direct' || n === 'noexit' || n === 'default') return L(`已经有叫 ${n} 的出口。`, `An exit called ${n} already exists.`);
  if (getGroup(n) || getRuleGroup(n)) return L(`已有名为 ${n} 的出口组或规则组。`, `An exit group or rule group named ${n} already exists.`);
  return '';
}
/* routeNameError says why n cannot name a new group: a route names any of
   them, so exits, exit groups and rule groups share one set of names */
function routeNameError(n) {
  if (!n) return L('起个名字。', 'Give it a name.');
  if (!/^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/.test(n)) return L('名称只能使用字母、数字、- 和 _，以字母开头，最多 32 个字符。', 'Use letters, digits, - and _, start with a letter, at most 32 characters.');
  if (['direct', 'noexit', 'default'].includes(n)) return L(`${n} 是内置路由名，不能用作名称。`, `${n} is a built-in route and cannot be used as a name.`);
  if (getExit(n)) return L(`名为 ${n} 的出口已存在。`, `An exit named ${n} already exists.`);
  if (getGroup(n) || getRuleGroup(n)) return L(`已有名为 ${n} 的出口组或规则组。`, `An exit group or rule group named ${n} already exists.`);
  return '';
}
/* fieldError shows what is wrong under a field of the dialog */
function fieldError(key, text) {
  const e = $(`#f-${key}-e`);
  if (e) e.textContent = text;
  const i = $(`#f-${key}`);
  if (i) i.setAttribute('aria-invalid', String(!!text));
  return !text;
}
/* rmGroupCmds is what deleting an exit group runs: its users move first */
function rmGroupCmds(g, to) {
  const dd = D();
  const cmds = [];
  if (dd.defaultExit === g.name) cmds.push(`pvm route default --via ${to}`);
  dd.vms.filter((v) => v.route === g.name).forEach((v) => cmds.push(`pvm route ${v.name} --via ${to}`));
  dd.ruleGroups.forEach((rg) => cmds.push(...ruleDiffCmds(rg.rules, movedRules(rg.rules, g.name, to), rg.name)));
  cmds.push(`pvm exit group rm ${g.name}`);
  return cmds;
}
function rmRuleGroupCmds(g, to) {
  const dd = D();
  const cmds = [];
  if (dd.defaultExit === g.name) cmds.push(`pvm route default --via ${to}`);
  dd.vms.filter((v) => v.route === g.name).forEach((v) => cmds.push(`pvm route ${v.name} --via ${to}`));
  cmds.push(`pvm route group rm ${g.name}`);
  return cmds;
}
/* a public key that signs a source's index or a package */
const KEY_RE = /^(ecdsa-sha2-nistp384|ecdsa-sha2-nistp521|ssh-ed25519) [A-Za-z0-9+/]+={0,2}( \S.*)?$/;
const area = (key, label, val, hint) => `<div class="field"><label for="f-${key}">${label}</label><textarea id="f-${key}" class="textarea input--mono" rows="3" data-i="dlg" data-key="${key}" data-k="dlg-${key}" spellcheck="false" placeholder="ssh-ed25519 AAAA…" aria-describedby="f-${key}-h">${esc(val)}</textarea><span class="hint" id="f-${key}-h">${hint}</span><span class="err" id="f-${key}-e" role="alert"></span></div>`;
const srcCmd = (f) => `pvm app source add ${f.name.trim() || '<name>'} ${f.link.trim() || '<index link>'} --key <public key>`;
const pkgTarget = (f) => (f.from === 'file' ? f.path : f.link.trim());
const pkgCmd = (f) => `pvm app plugin install ${pkgTarget(f) || '<package>'}${f.key.trim() ? ' --key <public key>' : ''}${f.unsigned ? ' --allow-unsigned' : ''}${f.override ? ' --override' : ''}`;
/* what the plugins of the programs ticked recommend that the VM lacks */
const installRecs = (v, ids) => (v ? recommendations(ids).filter((r) => String(v.set[r.k]) !== String(r.v)) : []);
function freeExitName(base) {
  let n = base;
  let i = 2;
  while (getExit(n)) { n = `${base}${i}`; i += 1; }
  return n;
}
function pseudoQr() {
  let s = 7;
  const cells = [];
  const finder = (r, c) => {
    const inF = (r0, c0) => r >= r0 && r < r0 + 7 && c >= c0 && c < c0 + 7;
    const f = inF(0, 0) ? [0, 0] : inF(0, 14) ? [0, 14] : inF(14, 0) ? [14, 0] : null;
    if (!f) return null;
    const rr = r - f[0];
    const cc = c - f[1];
    return rr === 0 || rr === 6 || cc === 0 || cc === 6 || (rr >= 2 && rr <= 4 && cc >= 2 && cc <= 4);
  };
  for (let r = 0; r < 21; r += 1) {
    for (let c = 0; c < 21; c += 1) {
      const f = finder(r, c);
      s = (s * 1103515245 + 12345) & 0x7fffffff;
      cells.push(`<i class="${(f === null ? s % 7 < 3 : f) ? 'b' : ''}"></i>`);
    }
  }
  return `<div class="qr" role="img" aria-label="${L('二维码（示意）', 'QR code (illustration)')}">${cells.join('')}</div>`;
}

const DLG = {
  /* --- starting a stopped VM from the Apps page when "ask first" is on --- */
  askStart: {
    render: (d) => {
      const p = prog(d.args.appId.split('/')[1]);
      const vmn = appVm(d.args.appId);
      return { title: L(`${esc(vmn)} 没有运行`, `${esc(vmn)} isn’t running`), icon: 'power', size: 'narrow',
        body: `<p>${L(`打开 ${esc(p.name)} 之前要先启动 ${esc(vmn)}，通常要十几秒。`, `${esc(vmn)} has to start before ${esc(p.name)} opens; that usually takes a few seconds.`)}</p>
          <label class="check"><input type="checkbox" data-c="dlg" data-key="noask" data-k="dlg-noask" ${d.form.noask ? 'checked' : ''}><span>${L('以后直接启动，不再询问', 'From now on, start without asking')}<small>${L('可以在设置里改回来。', 'You can change this back in Settings.')}</small></span></label>`,
        foot: cancelBtn() + dlgBtn(L(`启动 ${esc(vmn)} 并打开 ${esc(p.name)}`, `Start ${esc(vmn)} and open ${esc(p.name)}`), 'dlg-ok', 'btn--primary') };
    },
    ok: (d) => { if (d.form.noask) D().settings.ask = false; closeDlg(); launch(d.args.appId, d.args.src, { confirmed: true }); },
  },

  /* --- desktop / Start menu shortcut --- */
  shortcut: {
    init: (d) => {
      const id = d.args.appId;
      d.form.name = `${appName(id)} (${appVm(id)})`;
      d.form.desk = d.args.where !== 'start';
      d.form.start = d.args.where === 'start';
    },
    render: (d) => {
      const id = d.args.appId;
      const pid = id.split('/')[1];
      const none = !d.form.desk && !d.form.start;
      return { title: L('添加快捷方式', 'Add a shortcut'), icon: 'monitor',
        body: `<div class="preview-sc" aria-hidden="true"><div class="desk-icon">${appIcon(pid, '', '<span class="scut">p</span>')}<span class="nm" id="scPrev">${esc(d.form.name)}</span></div>
            <p class="hint" style="margin:0;color:var(--text)">${L('程序图标，右下角带一个小 pvm 角标，一看就知道它在虚拟机里。', 'The program’s icon with a small pvm badge at the bottom right, so it’s clear it runs in a VM.')}</p></div>
          ${fld('name', L('名称', 'Name'), d.form.name, { auto: true })}
          <fieldset style="border:0;padding:0;margin:0" class="form-stack"><legend class="flabel" style="margin-bottom:6px">${L('放在', 'Put it on')}</legend>
            <label class="check"><input type="checkbox" data-c="dlg" data-key="desk" data-k="dlg-desk" ${d.form.desk ? 'checked' : ''}><span>${L('桌面', 'The desktop')}</span></label>
            <label class="check"><input type="checkbox" data-c="dlg" data-key="start" data-k="dlg-start" ${d.form.start ? 'checked' : ''}><span>${L('开始菜单', 'The Start menu')}</span></label>
            ${none ? `<span class="err">${L('至少选一处。', 'Choose at least one.')}</span>` : ''}</fieldset>
          <div class="field"><span class="flabel">${L('目标', 'Target')}</span><div class="cmdline"><code>pvm-desktop.exe --launch ${esc(id)}</code></div>
            <span class="hint">${L('双击时不打开 PVM Desktop 主窗口，只显示一张启动小卡片；虚拟机没开会先启动。', 'Double-clicking doesn’t open the PVM Desktop window, only a small launch card; a stopped VM starts first.')}</span></div>`,
        foot: cancelBtn() + dlgBtn(L('添加快捷方式', 'Add shortcut'), 'dlg-ok', 'btn--primary', none || !d.form.name.trim() ? 'disabled' : '') };
    },
    onInput: (d, key) => {
      if (key === 'name') {
        const p = $('#scPrev');
        if (p) p.textContent = d.form.name;
        const okb = $('#dlg .dlg-foot .btn--primary');
        if (okb) okb.disabled = !d.form.name.trim() || (!d.form.desk && !d.form.start);
      }
    },
    ok: (d) => {
      const name = d.form.name.trim();
      D().shortcuts.push({ id: nid('sc'), app: d.args.appId, name, desk: d.form.desk, start: d.form.start });
      closeDlg();
      renderDesk();
      toast(d.form.desk && d.form.start ? L(`已把“${name}”加到桌面和开始菜单`, `Added “${name}” to the desktop and the Start menu`) : d.form.desk ? L(`已把“${name}”加到桌面`, `Added “${name}” to the desktop`) : L(`已把“${name}”加到开始菜单`, `Added “${name}” to the Start menu`));
    },
  },

  /* --- app settings of one VM --- */
  appSettings: {
    init: (d) => { d.form.set = { ...getVm(d.args.vm).set }; },
    render: (d) => ({ title: L(`${esc(d.args.vm)} 的应用设置`, `App settings for ${esc(d.args.vm)}`), icon: 'sliders', size: 'wide',
      body: `<p class="hint">${L('对这台虚拟机里的所有图形程序生效，按交互、安全和性能分组。', 'For every graphical program in this VM, in three groups: interaction, security and performance.')}</p>${appSettingsForm(d.form.set, 'dlg', d.args.vm)}
        ${(() => { const f = setFlags(getVm(d.args.vm).set, d.form.set); return f.length ? `<div class="cmdline"><code>${esc(`pvm app config ${d.args.vm} ${f.join(' ')}`)}</code></div>` : ''; })()}`,
      foot: cancelBtn() + dlgBtn(L('保存设置', 'Save settings'), 'dlg-ok', 'btn--primary', setFlags(getVm(d.args.vm).set, d.form.set).length ? '' : 'disabled') }),
    ok: (d) => {
      const v = getVm(d.args.vm);
      const flags = setFlags(v.set, d.form.set);
      const next = { ...d.form.set };
      closeDlg();
      quickTask([`更新 ${v.name} 的应用设置`, `Update app settings for ${v.name}`], { type: 'vm', id: v.name }, [`pvm app config ${v.name} ${flags.join(' ')}`], [['保存设置', 'Saving settings', 700, ['saved'], {}], ['重新连接已打开的窗口', 'Reconnecting open windows', 500, ['xpra: reconnected']]], () => { v.set = next; toast(L(`${v.name} 的应用设置已保存`, `Saved app settings for ${v.name}`)); });
    },
  },

  /* --- install programs --- */
  install: {
    init: (d) => { d.form.vm = d.args.vm || (getVm(D().defaultVm) ? D().defaultVm : (D().vms[0] || {}).name); d.form.sel = {}; },
    render: (d) => {
      const v = getVm(d.form.vm);
      const n = Object.keys(d.form.sel).filter((k) => d.form.sel[k]).length;
      return { title: L('安装程序', 'Install programs'), icon: 'download',
        body: `${d.args.vm ? '' : `<div class="field"><label for="f-ivm">${L('装到', 'Install into')}</label><select id="f-ivm" class="select" data-c="dlg" data-key="vm" data-k="dlg-vm">${D().vms.map((x) => opt(x.name, x.name, d.form.vm)).join('')}</select></div>`}
          <div class="form-stack">${CATALOG.filter((pid) => getPlugin(pid)).map((pid) => {
            const has = v && (v.apps.includes(pid) || v.cli.includes(pid));
            return `<label class="radio-card" style="${has ? 'opacity:.75' : ''}"><input type="checkbox" data-c="dlg-sel" data-key="${pid}" ${has ? 'disabled checked' : d.form.sel[pid] ? 'checked' : ''}>${appIcon(pid, 'appicon--sm')}<span><b>${esc(prog(pid).name)}</b><span class="hint">${prog(pid).gui ? L('图形程序，会出现在应用菜单里', 'Graphical; shows up in the app menu') : L('命令行程序', 'Command line')}${has ? L(' · 已安装', ' · installed') : ''}</span></span></label>`;
          }).join('')}</div>
          ${(() => {
            const recs = installRecs(v, Object.keys(d.form.sel).filter((k) => d.form.sel[k]));
            return recs.length ? `<div class="notice notice--info">${ic('info')}<div class="notice-body">${recLead(recs)}${recList(recs)}<div class="notice-actions">${btn(L('采用建议的设置', 'Apply recommended settings'), 'install-rec', { cls: 'btn--sm', dis: !!taskFor('vm', v.name), k: 'install-rec' })}</div></div></div>` : '';
          })()}
          ${n ? `<div class="cmdline"><code>${esc(`pvm app install ${d.form.vm} ${Object.keys(d.form.sel).filter((k) => d.form.sel[k]).join(' ')}`)}</code></div>` : ''}`,
        foot: cancelBtn() + dlgBtn(n ? L(`安装 ${n} 个程序`, `Install ${n} program${n > 1 ? 's' : ''}`) : L('安装', 'Install'), 'dlg-ok', 'btn--primary', n ? '' : 'disabled') };
    },
    ok: (d) => {
      const v = getVm(d.form.vm);
      const ids = Object.keys(d.form.sel).filter((k) => d.form.sel[k]);
      const hasWindows = v.apps.some((a) => CATALOG.includes(a) && prog(a).gui);
      closeDlg();
      startTask({
        kind: 'install', title: [`安装 ${ids.map((x) => prog(x).name).join('、')}`, `Install ${ids.map((x) => prog(x).name).join(', ')}`], obj: { type: 'vm', id: v.name },
        cmds: [`pvm app install ${v.name} ${ids.join(' ')}`], trees: [installTree(ids)], steps: installPhases(v.name, ids, 0, hasWindows),
        onDone: () => toast(L('程序装好了', 'Programs installed')),
      });
      renderAll();
    },
  },

  /* --- resources --- */
  resize: {
    init: (d) => { const v = getVm(d.args.vm); Object.assign(d.form, { cpus: v.cpus, mem: v.mem, disk: v.disk }); },
    live: true,
    render: (d) => {
      const v = getVm(d.args.vm);
      const changed = d.form.cpus !== v.cpus || d.form.mem !== v.mem || d.form.disk !== v.disk;
      const running = v.state !== 'stopped';
      const sl = (key, label, min, max, step, unit) => `<div class="field"><label for="rs-${key}">${label}</label><div class="slider-row"><input id="rs-${key}" type="range" min="${min}" max="${max}" step="${step}" value="${d.form[key]}" data-i="dlg" data-key="${key}" data-k="dlg-${key}" data-num="1"><output id="rs-${key}-o">${d.form[key]}${unit}</output></div></div>`;
      const flags = [];
      if (d.form.disk !== v.disk) flags.push(String(d.form.disk));
      if (d.form.cpus !== v.cpus) flags.push(`--cpus ${d.form.cpus}`);
      if (d.form.mem !== v.mem) flags.push(`--mem ${d.form.mem * 1024}`);
      return { title: L(`调整 ${esc(v.name)} 的资源`, `Resize ${esc(v.name)}`), icon: 'sliders',
        body: `${running ? notice('warn', 'warning', L(`先停止 ${esc(v.name)} 才能调整。`, `Stop ${esc(v.name)} before resizing it.`), btn(L(`停止 ${esc(v.name)}`, `Stop ${esc(v.name)}`), 'vm-stop', { vm: v.name, cls: 'btn--sm', dis: v.state !== 'running' })) : ''}
          ${sl('cpus', 'CPU', 1, 12, 1, '')}${sl('mem', L('内存', 'Memory'), 2, 24, 1, ' GB')}${sl('disk', L('磁盘', 'Disk'), v.disk, 200, 5, ' GB')}
          <p class="hint">${L(`磁盘只能加大，不能缩小（现在 ${v.disk} GB）。`, `The disk can only grow, never shrink (now ${v.disk} GB).`)}</p>
          ${changed ? `<div class="cmdline"><code>${esc(`pvm resize ${v.name} ${flags.join(' ')}`)}</code></div>` : ''}`,
        foot: cancelBtn() + dlgBtn(L(`调整 ${esc(v.name)}`, `Resize ${esc(v.name)}`), 'dlg-ok', 'btn--primary', !changed || running ? 'disabled' : '') };
    },
    ok: (d) => {
      const v = getVm(d.args.vm);
      const f = { ...d.form };
      const flags = [];
      if (f.disk !== v.disk) flags.push(String(f.disk));
      if (f.cpus !== v.cpus) flags.push(`--cpus ${f.cpus}`);
      if (f.mem !== v.mem) flags.push(`--mem ${f.mem * 1024}`);
      closeDlg();
      quickTask([`调整 ${v.name}`, `Resize ${v.name}`], { type: 'vm', id: v.name }, [`pvm resize ${v.name} ${flags.join(' ')}`], [['更新配置', 'Updating the configuration', 600, ['spec updated']], ['扩大磁盘', 'Growing the disk', f.disk !== v.disk ? 1200 : 300, [f.disk !== v.disk ? `disk ${v.disk}G -> ${f.disk}G` : 'disk unchanged']]], () => { Object.assign(v, { cpus: f.cpus, mem: f.mem, disk: f.disk }); toast(L(`${v.name} 已调整`, `${v.name} resized`)); });
    },
  },

  /* --- change exit of one VM --- */
  route: {
    init: (d) => { d.form.to = getVm(d.args.vm).route; },
    render: (d) => {
      const v = getVm(d.args.vm);
      const groups = routeChoices({ follow: true });
      return { title: L(`更换 ${esc(v.name)} 的出口`, `Change the exit for ${esc(v.name)}`), icon: 'globe',
        body: `<div class="form-stack" role="radiogroup" aria-label="${L('出口', 'Exit')}">${groups.map(([glabel, list]) => `<div class="radio-group-label">${esc(glabel)}</div>${list.map(([val, label, hint]) => `<label class="radio-card"><input type="radio" name="route" data-c="dlg" data-key="to" value="${esc(val)}" data-k="dlg-to-${esc(val)}" ${d.form.to === val ? 'checked' : ''}><span><b>${esc(label)}</b>${hint ? `<span class="hint">${esc(hint)}</span>` : ''}</span></label>`).join('')}`).join('')}</div>
          <div class="cmdline"><code>pvm route ${esc(v.name)} --via ${esc(d.form.to)}</code></div>`,
        foot: cancelBtn() + dlgBtn(d.form.to === v.route ? L('没有改动', 'No change') : L(`改用 ${esc(d.form.to === 'default' ? L('默认出口', 'the default') : exitLabel(d.form.to))}`, `Use ${esc(d.form.to === 'default' ? 'the default' : exitLabel(d.form.to))}`), 'dlg-ok', 'btn--primary', d.form.to === v.route ? 'disabled' : '') };
    },
    ok: (d) => {
      const v = getVm(d.args.vm);
      const to = d.form.to;
      closeDlg();
      quickTask([`${v.name} 改用 ${to}`, `${v.name} via ${to}`], { type: 'vm', id: v.name }, [`pvm route ${v.name} --via ${to}`], [['切换出口', 'Switching the exit', 900, [`${v.name}: route -> ${to}`]], ['检查连接', 'Checking the connection', 600, ['ok']]], () => { v.route = to; toast(L(`${v.name} 现在走 ${exitLabel(to === 'default' ? D().defaultExit : to)}`, `${v.name} now goes through ${exitLabel(to === 'default' ? D().defaultExit : to)}`)); });
    },
  },

  /* --- the command-line "open an app" dialog, kept but secondary --- */
  runCmd: {
    init: (d) => {
      const ws = d.args.ws ? D().ws.find((w) => w.id === d.args.ws) : null;
      d.form.vm = d.args.vm || (D().vms[0] || {}).name;
      d.form.cmd = ws ? `code ${ws.guest}` : '';
    },
    render: (d) => ({ title: L('用命令打开程序', 'Open a program by command'), icon: 'terminal',
      body: `<p class="hint">${L('常用程序直接在“应用”页或应用菜单里点图标打开。这里适合临时跑一条命令，比如带参数打开程序。', 'Open everyday programs from the Apps page or the app menu. This is for a one-off command, such as a program with arguments.')}</p>
        <div class="field"><label for="f-rvm">${L('虚拟机', 'VM')}</label><select id="f-rvm" class="select" data-c="dlg" data-key="vm" data-k="dlg-vm">${D().vms.map((x) => opt(x.name, `${x.name}${x.state === 'running' ? '' : L('（会先启动）', ' (starts first)')}`, d.form.vm)).join('')}</select></div>
        ${fld('cmd', L('命令', 'Command'), d.form.cmd, { mono: true, ph: 'xdg-open https://example.com', auto: true })}
        <div class="cmdline"><code id="rcPrev">${esc(`pvm app ${d.form.vm} -- ${d.form.cmd || '…'}`)}</code></div>`,
      foot: cancelBtn() + dlgBtn(L('打开', 'Open'), 'dlg-ok', 'btn--primary') }),
    onInput: (d) => { const p = $('#rcPrev'); if (p) p.textContent = `pvm app ${d.form.vm} -- ${d.form.cmd || '…'}`; },
    ok: (d) => {
      const cmd = (d.form.cmd || '').trim();
      if (!cmd) { const e = $('#f-cmd-e'); if (e) e.textContent = L('输入一条命令。', 'Enter a command.'); return; }
      const pid = cmd.split(/\s+/)[0].split('/').pop();
      closeDlg();
      launch(`${d.form.vm}/${pid}`, 'cmd', { cmd: `pvm app ${d.form.vm} -- ${cmd}`, confirmed: true });
    },
  },

  /* --- snapshots --- */
  snap: {
    init: (d) => { const v = getVm(d.args.vm); d.form.name = 'before-change'; d.form.ram = v.state === 'running'; },
    render: (d) => {
      const v = getVm(d.args.vm);
      const running = v.state === 'running';
      const err = nameError(d.form.name) && d.form.name ? (/^[a-z][a-z0-9-]{0,30}$/.test(d.form.name) ? '' : L('只能用小写字母、数字和连字符。', 'Lowercase letters, digits and hyphens only.')) : '';
      const dup = v.snaps.some((s) => s.name === d.form.name) ? L('已经有同名快照。', 'A snapshot with this name exists.') : '';
      return { title: L(`给 ${esc(v.name)} 拍快照`, `Take a snapshot of ${esc(v.name)}`), icon: 'camera', size: 'narrow',
        body: `${fld('name', L('名称', 'Name'), d.form.name, { auto: true })}${err || dup ? `<span class="err">${err || dup}</span>` : ''}
          <label class="check"><input type="checkbox" data-c="dlg" data-key="ram" data-k="dlg-ram" ${d.form.ram ? 'checked' : ''} ${running ? '' : 'disabled'}><span>${L('包含内存（运行状态）', 'Include memory (running state)')}<small>${running ? L(`恢复时直接回到现在的运行状态，但只能恢复到 QEMU ${esc(vmBuild(v))}。`, `Restores straight into the running state, but only into QEMU ${esc(vmBuild(v))}.`) : L(`${esc(v.name)} 没有运行，只能拍磁盘快照。`, `${esc(v.name)} isn’t running, so only a disk snapshot is possible.`)}</small></span></label>
          <div class="cmdline"><code>${esc(`pvm snapshot create ${v.name} ${d.form.name}${d.form.ram && running ? '' : ' --disk-only'}`)}</code></div>`,
        foot: cancelBtn() + dlgBtn(L('拍快照', 'Take snapshot'), 'dlg-ok', 'btn--primary', !d.form.name || err || dup ? 'disabled' : '') };
    },
    live: true,
    ok: (d) => {
      const v = getVm(d.args.vm);
      const name = d.form.name;
      const ram = d.form.ram && v.state === 'running';
      closeDlg();
      quickTask([`给 ${v.name} 拍快照 ${name}`, `Snapshot ${v.name}: ${name}`], { type: 'vm', id: v.name }, [`pvm snapshot create ${v.name} ${name}${ram ? '' : ' --disk-only'}`],
        [['暂停虚拟机', 'Pausing the VM', 400, ['paused']], [ram ? '保存内存和磁盘' : '保存磁盘', ram ? 'Saving memory and disk' : 'Saving the disk', 1500, ['written']], ['继续运行', 'Resuming', 400, [`snapshot ${name} created`]]],
        () => { v.snaps.unshift({ name, ram, build: vmBuild(v), at: ['刚刚', 'just now'], size: ram ? `${(v.mem * 0.7).toFixed(1)} GB` : '1.2 GB' }); toast(L(`快照 ${name} 拍好了`, `Snapshot ${name} taken`)); });
    },
  },
  restoreSnap: confirmDlg({
    title: (d) => L(`恢复到 ${esc(d.args.snap)}？`, `Restore ${esc(d.args.snap)}?`),
    icon: 'refresh',
    body: (d) => {
      const v = getVm(d.args.vm);
      const s = v.snaps.find((x) => x.name === d.args.snap);
      return `<p>${L(`${esc(v.name)} 会回到 ${esc(P(s.at))}拍快照时的样子。之后的所有改动都会丢失，包括磁盘上的文件。`, `${esc(v.name)} goes back to how it was when the snapshot was taken, ${esc(P(s.at))}. Every change since is lost, files on its disk included.`)}</p>${s.ram ? `<p class="hint">${L(`这是内存快照：${esc(v.name)} 会直接回到当时的运行状态。`, `This is a RAM snapshot: ${esc(v.name)} returns straight to its running state.`)}</p>` : `<p class="hint">${L(`恢复后 ${esc(v.name)} 处于关机状态。`, `${esc(v.name)} is off after the restore.`)}</p>`}<div class="cmdline"><code>${esc(`pvm snapshot restore ${v.name} ${s.name}`)}</code></div>`;
    },
    ok: (d) => L(`恢复到 ${esc(d.args.snap)}`, `Restore ${esc(d.args.snap)}`),
    run: (d) => {
      const v = getVm(d.args.vm);
      const s = v.snaps.find((x) => x.name === d.args.snap);
      closeDlg();
      v.state = s.ram ? 'starting' : 'stopping';
      quickTask([`${v.name} 恢复到 ${s.name}`, `Restore ${v.name} to ${s.name}`], { type: 'vm', id: v.name }, [`pvm snapshot restore ${v.name} ${s.name}`], [['停止虚拟机', 'Stopping the VM', 600, ['stopped']], ['恢复磁盘', 'Restoring the disk', 1200, ['disk restored']], [s.ram ? '恢复内存' : '完成', s.ram ? 'Restoring memory' : 'Finishing', 800, [s.ram ? 'memory restored; running' : 'done']]],
        () => { v.state = s.ram ? 'running' : 'stopped'; v.up = 0; toast(L(`${v.name} 已恢复到 ${s.name}`, `${v.name} restored to ${s.name}`)); });
    },
  }),
  rmSnap: confirmDlg({
    title: (d) => L(`删除快照 ${esc(d.args.snap)}？`, `Delete snapshot ${esc(d.args.snap)}?`),
    body: (d) => `<p>${L(`删除后就不能再恢复到这个快照。${esc(d.args.vm)} 本身不受影响。`, `You can’t restore this snapshot afterwards. ${esc(d.args.vm)} itself is unaffected.`)}</p><div class="cmdline"><code>${esc(`pvm snapshot rm ${d.args.vm} ${d.args.snap}`)}</code></div>`,
    ok: (d) => L(`删除快照 ${esc(d.args.snap)}`, `Delete snapshot ${esc(d.args.snap)}`),
    run: (d) => {
      const v = getVm(d.args.vm);
      closeDlg();
      quickTask([`删除快照 ${d.args.snap}`, `Delete snapshot ${d.args.snap}`], { type: 'snap', id: `${v.name}/${d.args.snap}` }, [`pvm snapshot rm ${v.name} ${d.args.snap}`], [['删除', 'Deleting', 700, ['removed']]], () => { v.snaps = v.snaps.filter((s) => s.name !== d.args.snap); toast(L('快照已删除', 'Snapshot deleted')); });
    },
  }),

  /* --- delete a VM --- */
  rmVm: confirmDlg({
    title: (d) => L(`删除 ${esc(d.args.vm)}？`, `Delete ${esc(d.args.vm)}?`),
    body: (d) => {
      const v = getVm(d.args.vm);
      const ws = D().ws.filter((w) => w.vm === v.name);
      const zh = [`${esc(v.name)} 的磁盘`].concat(v.snaps.length ? [`${v.snaps.length} 个快照`] : [], v.ports.length ? [`${v.ports.length} 个端口映射`] : []);
      const en = [`${esc(v.name)}’s disk`].concat(v.snaps.length ? [`${v.snaps.length} snapshot${v.snaps.length > 1 ? 's' : ''}`] : [], v.ports.length ? [`${v.ports.length} port map${v.ports.length > 1 ? 's' : ''}`] : []);
      const join = (a, sep, last) => (a.length > 1 ? `${a.slice(0, -1).join(sep)}${last}${a[a.length - 1]}` : a[0]);
      return `<p>${L(`会删除${join(zh, '、', '和')}，不能撤销。`, `Deletes ${join(en, ', ', ' and ')}. This can’t be undone.`)}</p>
        <p>${L(`它的程序会从应用菜单、收藏和桌面快捷方式里一起移除。`, 'Its programs leave the app menu, favorites and desktop shortcuts too.')}</p>
        ${ws.length ? `<p class="hint">${L(`工作区 ${esc(ws.map((w) => w.id).join('、'))} 的主机文件夹不受影响。`, `Host folders of workspace ${esc(ws.map((w) => w.id).join(', '))} stay.`)}</p>` : ''}
        ${v.state !== 'stopped' ? `<p class="hint">${L(`${esc(v.name)} 正在运行，会先停止。`, `${esc(v.name)} is running and stops first.`)}</p>` : ''}
        <div class="cmdline"><code>${esc(`pvm rm ${v.name} -y`)}</code></div>`;
    },
    ok: (d) => L(`删除 ${esc(d.args.vm)}`, `Delete ${esc(d.args.vm)}`),
    run: (d) => {
      const name = d.args.vm;
      closeDlg();
      if (S.ui.view === 'vm' && S.ui.vm === name) S.ui.view = 'vms';
      quickTask([`删除 ${name}`, `Delete ${name}`], { type: 'vm', id: name }, [`pvm rm ${name} -y`], [['停止', 'Stopping', 500, ['stopped']], ['删除磁盘和快照', 'Deleting disk and snapshots', 1000, ['removed']]], () => {
        dropVm(name);
        toast(L(`${name} 已删除`, `${name} deleted`));
      });
    },
  }),

  /* --- delete a VM that did not finish starting, and create it again --- */
  recreate: confirmDlg({
    title: (d) => L(`删除 ${esc(d.args.vm)} 并重新创建？`, `Delete ${esc(d.args.vm)} and create it again?`),
    body: (d) => {
      const v = getVm(d.args.vm);
      const nm = `<b>${esc(v.name)}</b>`;
      const spec = `${esc(v.image)} · ${v.cpus} CPU · ${v.mem} GB · ${v.disk} GB`;
      return `<p>${L(`将删除虚拟机 ${nm} 和它的磁盘，里面的文件都会丢失。它的设置会保留：删除后会打开按这些设置填好的新建页面，核对后再创建。`, `This deletes the VM ${nm} and its disk, with every file in it. Its settings are kept: the New VM form opens filled in with them, for you to check before it is created again.`)}</p>
        <p class="hint">${L(`保留：${spec}，以及出口、程序和应用设置。`, `Kept: ${spec}, with its exit, programs and app settings.`)}</p>
        <div class="cmdline"><code>${esc(`pvm rm ${v.name} -y`)}</code></div>`;
    },
    ok: (d) => L(`删除 ${esc(d.args.vm)}`, `Delete ${esc(d.args.vm)}`),
    /* the settings are read before the delete: once the VM is gone, nothing holds them */
    run: (d) => {
      const v = getVm(d.args.vm);
      const kept = createTemplate(v);
      closeDlg();
      quickTask([`删除 ${v.name}`, `Delete ${v.name}`], { type: 'vm', id: v.name }, [`pvm rm ${v.name} -y`],
        [...(v.state !== 'stopped' ? [['停止', 'Stopping', 500, ['stopped']]] : []), ['删除磁盘', 'Deleting the disk', 800, ['removed']]], () => {
          dropVm(v.name);
          prefillCreate(kept);
          goView('create');
          toast(L(`${v.name} 已删除，新建页已按它的设置填好`, `${v.name} was deleted; New VM is filled in with its settings`));
        });
      renderAll();
    },
  }),

  /* --- uninstall a program --- */
  uninstall: confirmDlg({
    title: (d) => L(`从 ${esc(appVm(d.args.appId))} 卸载 ${esc(appName(d.args.appId))}？`, `Uninstall ${esc(appName(d.args.appId))} from ${esc(appVm(d.args.appId))}?`),
    body: (d) => {
      const vmn = appVm(d.args.appId);
      const name = appName(d.args.appId);
      const st = getVm(vmn).state;
      const first = st === 'stopped' ? L(`<b>${esc(vmn)}</b> 没有运行：会先启动它，再卸载。`, `<b>${esc(vmn)}</b> is not running: it starts first, then the program is uninstalled.`) : st === 'starting' ? L(`<b>${esc(vmn)}</b> 正在启动：等它就绪再卸载。`, `<b>${esc(vmn)}</b> is starting: the uninstall waits until it is ready.`) : '';
      return `<p>${L(`会从 ${esc(vmn)} 删除 ${esc(name)} 的程序文件和系统软件包，收藏、最近使用和快捷方式里的入口也一起移除。`, `This removes the program files and system packages of ${esc(name)} from ${esc(vmn)}, and its favorite, recent and shortcut entries.`)}</p>
        <p class="hint">${L('你在虚拟机 ~ 下的文件和设置会保留。', 'Your files and settings under ~ in the VM stay.')}</p>${first ? `<p class="hint">${first}</p>` : ''}
        <div class="cmdline"><code>${esc(`pvm app uninstall ${vmn} ${d.args.appId.split('/')[1]} -y`)}</code></div>`;
    },
    ok: (d) => (getVm(appVm(d.args.appId)).state === 'stopped' ? L(`启动 ${esc(appVm(d.args.appId))} 并卸载`, `Start ${esc(appVm(d.args.appId))} and uninstall`) : L(`卸载 ${esc(appName(d.args.appId))}`, `Uninstall ${esc(appName(d.args.appId))}`)),
    run: (d) => {
      const id = d.args.appId;
      const v = getVm(appVm(id));
      const pid = id.split('/')[1];
      closeDlg();
      const go = () => quickTask([`从 ${v.name} 卸载 ${appName(id)}`, `Uninstall ${appName(id)} from ${v.name}`], { type: 'vm', id: v.name }, [`pvm app uninstall ${v.name} ${pid} -y`], [['卸载', 'Uninstalling', 1100, [`removed ${pid} and its packages; ~ is kept`]]], () => {
        const dd = D();
        v.apps = v.apps.filter((x) => x !== pid);
        v.cli = v.cli.filter((x) => x !== pid);
        dd.order = dd.order.filter((x) => x !== id);
        dd.favs = dd.favs.filter((x) => x !== id);
        dd.recent = dd.recent.filter((x) => x !== id);
        dd.shortcuts = dd.shortcuts.filter((s) => s.app !== id);
        S.appWins = S.appWins.filter((w) => w.app !== id);
        toast(L(`已从 ${v.name} 卸载 ${appName(id)}`, `Uninstalled ${appName(id)} from ${v.name}`));
      });
      if (v.state === 'running' || v.state === 'failed') go();
      else whenRunning(v, go, L('卸载程序', 'uninstall the program'));
      renderAll();
    },
  }),

  /* --- images --- */
  imgRm: confirmDlg({
    title: (d) => (d.args.v ? L(`删除 ${esc(d.args.spec)} 的黄金镜像 v${d.args.v}？`, `Remove golden image v${d.args.v} of ${esc(d.args.spec)}?`) : L(`删除 ${esc(d.args.spec)} 的基础镜像？`, `Remove the base image of ${esc(d.args.spec)}?`)),
    body: (d) => {
      const img = getImg(d.args.spec);
      const g = img.golden.find((x) => x.v === d.args.v);
      const newest = g && g === img.golden[0];
      const what = !g ? L('下次制作这个镜像时会重新下载。', 'The next bake of this image downloads it again.') : newest ? L('这是最新的黄金版本：之后用这个镜像新建虚拟机时会重新制作，要多花几分钟。', 'It is the newest golden version: the next VM made from this image bakes it again, which takes a few minutes.') : L('这是旧版本，新建虚拟机不会再用它。', 'It is an older version: new VMs no longer use it.');
      return `<p>${L(`将删除文件 ${esc(imgFile(img, g))}（${esc(g ? g.size : img.base)}）。`, `This deletes ${esc(imgFile(img, g))} (${esc(g ? g.size : img.base)}).`)}</p><p class="hint">${what}</p>
        <div class="cmdline"><code>${esc(`pvm image rm ${img.spec} ${g ? `v${g.v}` : '--base'} -y`)}</code></div>`;
    },
    ok: () => L('删除', 'Remove'),
    run: (d) => {
      const img = getImg(d.args.spec);
      const v = d.args.v;
      closeDlg();
      quickTask([`删除 ${img.spec} 的镜像`, `Remove image ${img.spec}`], { type: 'image', id: img.spec }, [`pvm image rm ${img.spec} ${v ? `v${v}` : '--base'} -y`], [['删除', 'Removing', 600, ['removed']]], () => {
        if (v) img.golden = img.golden.filter((x) => x.v !== v);
        else img.base = null;
        img.ready = img.golden.length > 0;
        toast(L(`已删除 ${img.spec} 的${v ? `黄金镜像 v${v}` : '基础镜像'}`, `Removed the ${v ? `golden image v${v}` : 'base image'} of ${img.spec}`));
      });
      renderAll();
    },
  }),
  imgPrune: confirmDlg({
    title: () => L('清理不用的镜像？', 'Clean up unused images?'),
    body: () => {
      const old = pruneList();
      return `<p>${L('将删除没有虚拟机在用的旧黄金版本，以及不属于任何镜像的文件。', 'This deletes the older golden versions that no VM uses, and files that belong to no image.')}</p>
        <p class="hint">${old.length ? L(`会删除的旧版本：${esc(old.map(([i, g]) => `${i.spec} v${g.v}（${g.size}）`).join('、'))}。`, `Older versions to delete: ${esc(old.map(([i, g]) => `${i.spec} v${g.v} (${g.size})`).join(', '))}.`) : L('没有不用的旧版本：只会删除不属于任何镜像的文件（如果有）。', 'No older version is unused: only files that belong to no image are deleted, if there are any.')}</p>
        <p class="hint">${L('每个镜像最新的黄金版本，以及虚拟机在用的镜像，都会保留。', 'The newest golden version of each image, and every image a VM uses, are kept.')}</p>
        <div class="cmdline"><code>pvm image prune -y</code></div>`;
    },
    ok: () => L('清理', 'Clean up'),
    run: () => {
      const old = pruneList();
      closeDlg();
      quickTask(['清理不用的镜像', 'Prune unused images'], { type: 'image', id: '__prune' }, ['pvm image prune -y'], [['删除', 'Removing', 700, old.length ? old.map(([i, g]) => `removed golden/${imgFile(i, g)}`) : ['nothing to prune']]], () => {
        old.forEach(([i, g]) => { i.golden = i.golden.filter((x) => x !== g); });
        toast(old.length ? L(`删除了 ${old.length} 个旧版本`, `Removed ${old.length} older version${old.length > 1 ? 's' : ''}`) : L('没有要清理的', 'Nothing to clean up'));
      });
      renderAll();
    },
  }),

  /* --- install the downloaded update --- */
  installUpd: confirmDlg({
    danger: false,
    icon: 'download',
    title: () => L(`安装 PVM Desktop ${esc(D().update)}？`, `Install PVM Desktop ${esc(D().update)}?`),
    body: () => `<p>${L('PVM Desktop 会关闭，让安装程序替换它。装好后重新打开即可。', 'PVM Desktop closes so that the installer can replace it. Open it again once it is installed.')}</p><p class="hint">${L('需要时，安装程序会请你先停止正在运行的虚拟机和守护进程。', 'When it needs to, the installer asks you to stop the running VMs and the daemon first.')}</p>`,
    ok: () => L('安装并重启', 'Install and restart'),
    run: () => { closeDlg(); installUpdate(); },
  }),

  /* --- add an exit: a small wizard --- */
  addExit: {
    init: (d) => { Object.assign(d.form, { type: null, vpsMode: 'token', src: 'sub', link: '', file: '', invite: '', server: '', token: '', ssh: '', transport: 'auto', node: null, nodeQ: '' }); },
    render: (d) => {
      const f = d.form;
      const stepNames = f.type === 'mihomo' ? [L('类型', 'Type'), L('来源', 'Source'), L('节点', 'Node')] : [L('类型', 'Type'), L('设置', 'Details')];
      const stepsBar = `<div class="wizard-steps" aria-label="${L('步骤', 'Steps')}">${stepNames.map((n, i) => (i === d.step ? `<b aria-current="step">${i + 1}. ${n}</b>` : `<span>${i + 1}. ${n}</span>`)).join(`<span aria-hidden="true">›</span>`)}</div>`;
      if (d.step === 0) {
        const card = (id, icon, t, s) => `<button type="button" class="type-card" data-a="wz-type" data-id="${id}" ${id === 'invite' ? 'data-autofocus' : ''}><span class="ti">${ic(icon)}</span><span><b>${t}</b><span>${s}</span></span></button>`;
        return { title: L('添加出口', 'Add an exit'), icon: 'globe', size: 'wide',
          body: `${stepsBar}<div class="type-grid">
            ${card('invite', 'link', L('用邀请加入', 'Join with an invite'), L('别人给你的 pvmx1: 邀请，只能用一次。', 'A pvmx1: invite someone gave you. It works once.'))}
            ${card('vps', 'server', L('自己的 VPS', 'Your own VPS'), L('填服务器和 token，或者用 SSH 一键部署 pvm-exit。', 'Enter a server and token, or deploy pvm-exit over SSH in one step.'))}
            ${card('warp', 'cloud', 'Cloudflare WARP', L('注册一台新的 WARP 设备，用它当出口。', 'Register a new WARP device and use it as the exit.'))}
            ${card('mihomo', 'route', L('导入 Mihomo', 'Import Mihomo'), L('从配置文件或订阅链接导入节点，选一个当出口。', 'Import nodes from a config file or a subscription link and pick one.'))}
          </div>`,
          foot: cancelBtn() };
      }
      const nameErr = exitNameError(f.name);
      const nameFld = `${fld('name', L('出口名称', 'Exit name'), f.name, { auto: true, hint: L('小写字母、数字和连字符。', 'Lowercase letters, digits and hyphens.') })}${f.name && nameErr ? `<span class="err">${nameErr}</span>` : ''}`;
      const back = dlgBtn(L('上一步', 'Back'), 'wz-back', 'btn--ghost');
      if (f.type === 'invite') {
        const bad = f.invite && !/^pvmx1:\S+$/.test(f.invite.trim());
        return { title: L('用邀请加入', 'Join with an invite'), icon: 'link', size: 'wide',
          body: `${stepsBar}${nameFld}
            <div class="field"><label for="f-invite">${L('邀请', 'Invite')}</label><textarea id="f-invite" class="textarea input--mono" data-i="dlg" data-key="invite" data-k="dlg-invite" placeholder="pvmx1:…" spellcheck="false">${esc(f.invite)}</textarea><span class="hint">${L('以 pvmx1: 开头，只能用一次。它会从标准输入传给 pvm，不出现在命令行里。', 'Starts with pvmx1: and works once. It reaches pvm on standard input, never on the command line.')}</span>${bad ? `<span class="err">${L('邀请要以 pvmx1: 开头，是一整串没有空格的文字。', 'An invite is one word starting with pvmx1:.')}</span>` : ''}</div>
            <div class="cmdline"><code>${esc(`pvm exit add ${f.name || '…'} --invite -`)}</code></div>`,
          foot: back + cancelBtn() + dlgBtn(L('加入', 'Join'), 'dlg-ok', 'btn--primary', nameErr || !f.invite.trim() || bad ? 'disabled' : '') };
      }
      if (f.type === 'vps') {
        const tok = f.vpsMode === 'token';
        return { title: L('添加自己的 VPS', 'Add your own VPS'), icon: 'server', size: 'wide',
          body: `${stepsBar}${nameFld}
            <div class="seg" role="group" aria-label="${L('方式', 'Method')}"><button type="button" aria-pressed="${tok}" data-a="wz-vps" data-id="token">${L('服务器和 token', 'Server and token')}</button><button type="button" aria-pressed="${!tok}" data-a="wz-vps" data-id="ssh">${L('用 SSH 一键部署', 'Deploy over SSH')}</button></div>
            ${tok ? `${fld('server', L('服务器', 'Server'), f.server, { mono: true, ph: 'vps.example.com:18443' })}${fld('token', 'Token', f.token, { type: 'password', mono: true, hint: L('只保存在本机，用文件传给 pvm，不出现在命令行里。', 'Kept on this host only and passed to pvm in a file, never on the command line.') })}
                <div class="field"><label for="f-tr">${L('传输方式', 'Transport')}</label><select id="f-tr" class="select" data-c="dlg" data-key="transport" data-k="dlg-transport">${opt('auto', L('自动', 'Auto'), f.transport)}${opt('udp', 'UDP', f.transport)}${opt('tcp', 'TCP', f.transport)}</select></div>
                <div class="cmdline"><code>${esc(`pvm exit add ${f.name || '…'} --server ${f.server || '…'} --token-file -${f.transport !== 'auto' ? ` --transport ${f.transport}` : ''}`)}</code></div>`
              : `${fld('ssh', L('SSH 地址', 'SSH address'), f.ssh, { mono: true, ph: 'root@vps.example.com' })}
                <p class="hint">${L('会在服务器上安装并启动 pvm-exit，再把这台电脑加为它的客户端。需要服务器的 root 或 sudo 权限；用本机已有的 SSH 密钥登录。', 'Installs and starts pvm-exit on the server, then adds this host as its client. Needs root or sudo on the server; signs in with your existing SSH key.')}</p>
                <div class="cmdline"><code>${esc(`pvm exit deploy ${f.name || '…'} --ssh ${f.ssh || '…'}`)}</code></div>`}`,
          foot: back + cancelBtn() + dlgBtn(tok ? L('添加', 'Add') : L('部署并添加', 'Deploy and add'), 'dlg-ok', 'btn--primary', nameErr || (tok ? !f.server.trim() || !f.token : !f.ssh.trim()) ? 'disabled' : '') };
      }
      if (f.type === 'warp') {
        return { title: L('添加 Cloudflare WARP', 'Add Cloudflare WARP'), icon: 'cloud', size: 'wide',
          body: `${stepsBar}${nameFld}<p>${L('会在 Cloudflare 注册一台新的 WARP 设备，并用它作为出口。删除这个出口时会一起删除这台设备。', 'This registers a new Cloudflare WARP device and uses it as the exit. Deleting the exit deletes the device too.')}</p><div class="cmdline"><code>${esc(`pvm exit add-warp ${f.name || '…'}`)}</code></div>`,
          foot: back + cancelBtn() + dlgBtn(L('注册并添加', 'Register and add'), 'dlg-ok', 'btn--primary', nameErr ? 'disabled' : '') };
      }
      /* mihomo */
      if (d.step === 1) {
        const sub = f.src === 'sub';
        let host = '';
        let bad = '';
        if (sub && f.link) { try { const u = new URL(f.link.trim()); host = u.hostname; if (u.protocol !== 'https:') bad = L('需要 https:// 开头的订阅链接。', 'The link must start with https://.'); } catch (e) { bad = L('这不像一个链接。', 'That doesn’t look like a link.'); } }
        const t = d.importTask && D().tasks.find((x) => x.id === d.importTask);
        return { title: L('导入 Mihomo', 'Import Mihomo'), icon: 'route', size: 'wide',
          body: `${stepsBar}${nameFld}
            <div class="seg" role="group" aria-label="${L('来源', 'Source')}"><button type="button" aria-pressed="${sub}" data-a="wz-src" data-id="sub">${L('订阅链接', 'Subscription link')}</button><button type="button" aria-pressed="${!sub}" data-a="wz-src" data-id="file">${L('配置文件', 'Config file')}</button></div>
            ${sub ? `<div class="field"><label for="f-link">${L('订阅链接', 'Subscription link')}</label><input id="f-link" class="input input--mono" type="password" data-i="dlg" data-key="link" data-k="dlg-link" value="${esc(f.link)}" autocomplete="off" spellcheck="false" aria-describedby="f-link-h">
                <span class="hint" id="f-link-h">${L('链接含有订阅 token，只保存在本机，只显示主机名；订阅由本机直接下载，服务商会看到本机的公网地址。', 'The link holds a subscription token. It stays on this host and only its host name is shown; this host downloads the subscription itself, so the provider sees this host’s public address.')}</span>
                ${host && !bad ? `<span class="hint">${L('来源：', 'Source: ')}<code>${esc(host)}</code></span>` : ''}${bad ? `<span class="err">${bad}</span>` : ''}
                <span><button type="button" class="linkbtn" data-a="wz-sample">${L('填入示例链接', 'Fill in a sample link')}</button></span></div>`
              : `<div class="field"><span class="flabel">${L('配置文件', 'Config file')}</span><div class="row-gap">${btn(L('选择文件…', 'Choose a file…'), 'wz-file', { cls: 'btn--sm' })}${f.file ? `<code>${esc(f.file)}</code>` : `<span class="hint">${L('Mihomo / Clash 的 YAML 配置', 'A Mihomo / Clash YAML config')}</span>`}</div></div>`}
            ${t ? `<div>${progressBar(t)}<p class="hint" style="margin:6px 0 0"><span data-ts="${t.id}">${esc(P(t.steps[t.i] ? t.steps[t.i].label : ''))}</span></p></div>` : ''}
            <div class="cmdline"><code>${esc(sub ? `pvm exit import ${f.name || '…'} --subscription - --list` : `pvm exit import ${f.name || '…'} --file ${f.file || '…'} --list`)}</code></div><p class="hint" style="margin-top:-8px">${sub ? L('先读出节点列表，选好节点后才添加出口。链接从标准输入传给 pvm，不出现在命令行和任务记录里。', 'This reads the node list first; the exit is added once you pick a node. The link reaches pvm on standard input and never appears on the command line or in the task log.') : L('先读出节点列表，选好节点后才添加出口。', 'This reads the node list first; the exit is added once you pick a node.')}</p>`,
          foot: back + cancelBtn() + dlgBtn(t ? L('正在读取…', 'Reading…') : L('读取节点', 'Read nodes'), 'wz-import', 'btn--primary', nameErr || t || (sub ? !f.link || bad : !f.file) ? 'disabled' : '') };
      }
      const nodes = d.nodes.filter((n) => !f.nodeQ || n.n.toLowerCase().includes(f.nodeQ.toLowerCase()));
      return { title: L('选一个节点', 'Pick a node'), icon: 'route', size: 'wide',
        body: `${stepsBar}<p class="hint">${L(`${esc(f.src === 'sub' ? d.host : f.file)} 里有 ${d.nodes.length} 个节点。选一个当出口，之后可以在出口详情里编辑链路。`, `${esc(f.src === 'sub' ? d.host : f.file)} has ${d.nodes.length} nodes. Pick one as the exit; edit the chain later in the exit’s details.`)}</p>
          <div class="search" style="max-width:none">${ic('search')}<input class="input" type="search" data-i="dlg-nodeq" data-k="dlg-nodeq" value="${esc(f.nodeQ)}" placeholder="${L('搜索节点', 'Search nodes')}" aria-label="${L('搜索节点', 'Search nodes')}"></div>
          <div class="nodes" role="radiogroup" aria-label="${L('节点', 'Nodes')}" id="wzNodes">${nodes.map((n) => `<label class="node ${f.node === n.n ? 'cur' : ''}"><input type="radio" name="wznode" value="${esc(n.n)}" data-c="dlg" data-key="node" data-k="dlg-node-${esc(n.n)}" ${f.node === n.n ? 'checked' : ''} style="accent-color:var(--accent-solid)"><span class="grow"><b>${esc(n.n)}</b></span><span class="lat">${n.ms} ms</span></label>`).join('')}</div>
          <div class="cmdline"><code>${esc(`pvm exit import ${f.name} ${f.src === 'sub' ? '--subscription -' : `--file ${f.file}`}${f.node ? ` --select "${f.node}"` : ''}`)}</code></div>`,
        foot: dlgBtn(L('上一步', 'Back'), 'wz-back', 'btn--ghost') + cancelBtn() + dlgBtn(L(`添加 ${esc(f.name)}`, `Add ${esc(f.name)}`), 'dlg-ok', 'btn--primary', f.node ? '' : 'disabled') };
    },
    live: true,
    ok: (d) => {
      const f = d.form;
      const name = f.name;
      if (f.type === 'mihomo') {
        const nodes = d.nodes;
        const node = f.node;
        const src = f.src === 'sub' ? { type: 'sub', host: d.host } : { type: 'file', file: f.file };
        closeDlg();
        S.ui.exitsTab = 'exits';
        const mt = quickTask([`添加出口 ${name}`, `Add exit ${name}`], { type: 'exit', id: name }, [`pvm exit import ${name} ${f.src === 'sub' ? '--subscription -' : `--file ${f.file}`} --select "${node}"`],
          [['导入节点', 'Importing nodes', 800, [`${nodes.length} nodes`]], ['连接节点', 'Connecting to the node', 800, [`${node}: handshake ok`]], ['查询出口位置', 'Looking up the exit’s place', 600, ['203.0.113.30 (Tokyo, JP)']]], () => {
            D().exits.push({ name, kind: 'mihomo', src, nodes, chain: [node], auto: f.src === 'sub' ? '24h' : 'off', last: { ago: ['刚刚', 'just now'], ok: true, add: [], del: [] }, missing: null, tz: 'auto', tzAuto: 'Asia/Tokyo', locale: 'auto', localeAuto: 'ja_JP.UTF-8', test: null });
            S.ui.exitSel = name;
            toast(L(`出口 ${name} 添加好了`, `Exit ${name} added`));
          });
        S.ui.pendingExit = { name, task: mt.id, kind: 'mihomo' };
        renderAll();
        return;
      }
      const cmds = { invite: `pvm exit add ${name} --invite -`, vps: f.vpsMode === 'token' ? `pvm exit add ${name} --server ${f.server} --token-file -` : `pvm exit deploy ${name} --ssh ${f.ssh}`, warp: `pvm exit add-warp ${name}` }[f.type];
      const st = {
        invite: [['兑换邀请', 'Redeeming the invite', 900, ['invite accepted']], ['建立隧道', 'Bringing up the tunnel', 900, ['handshake ok']], ['查询出口位置', 'Looking up the exit’s place', 700, ['203.0.113.40 (Osaka, JP)']]],
        vps: f.vpsMode === 'token' ? [['连接服务器', 'Connecting to the server', 900, ['ok']], ['建立隧道', 'Bringing up the tunnel', 900, ['handshake ok']], ['查询出口位置', 'Looking up the exit’s place', 700, ['203.0.113.40 (Osaka, JP)']]]
          : [['SSH 登录', 'Signing in over SSH', 900, ['ok']], ['安装 pvm-exit', 'Installing pvm-exit', 1500, ['pvm-exit installed and running']], ['加入这台电脑', 'Adding this host', 900, ['peer added']], ['查询出口位置', 'Looking up the exit’s place', 700, ['203.0.113.40 (Osaka, JP)']]],
        warp: [['注册 WARP 设备', 'Registering a WARP device', 1200, ['device registered']], ['建立隧道', 'Bringing up the tunnel', 900, ['handshake ok']]],
      }[f.type];
      closeDlg();
      S.ui.exitsTab = 'exits';
      const t = quickTask([`添加出口 ${name}`, `Add exit ${name}`], { type: 'exit', id: name }, [cmds], st, () => {
        if (f.type === 'warp') D().exits.push({ name, kind: 'warp', endpoint: '203.0.113.20:2408', account: 'free', tz: 'auto', tzAuto: 'Asia/Singapore', locale: 'auto', localeAuto: 'en_SG.UTF-8', test: null });
        else D().exits.push({ name, kind: 'pvm', server: f.type === 'vps' && f.vpsMode === 'token' ? f.server : 'vps.example.com:18443', endpoint: '203.0.113.40:51820', transport: f.transport || 'auto', tunnel: '100.99.1.3', tz: 'auto', tzAuto: 'Asia/Tokyo', locale: 'auto', localeAuto: 'ja_JP.UTF-8', ipMode: 'static', ipScope: 'country', base: { ip: '203.0.113.40', place: 'Osaka, JP' }, test: null, peers: 1 });
        S.ui.exitSel = name;
        toast(L(`出口 ${name} 添加好了`, `Exit ${name} added`));
      });
      S.ui.pendingExit = { name, task: t.id, kind: f.type === 'warp' ? 'warp' : 'pvm' };
      renderAll();
    },
  },

  /* --- WireGuard export --- */
  wg: {
    init: (d) => { d.form.peer = 'phone'; },
    render: (d) => {
      const e = getExit(d.args.exit);
      const conf = `[Interface]\nPrivateKey = YOUR_PRIVATE_KEY\nAddress = 100.99.1.20/32\nDNS = 100.99.1.1\n\n[Peer]\nPublicKey = SERVER_PUBLIC_KEY\nEndpoint = ${e.endpoint}\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25`;
      return { title: L(`导出 ${esc(e.name)} 的 WireGuard 配置`, `Export a WireGuard config for ${esc(e.name)}`), icon: 'qr', size: 'wide',
        body: `${fld('peer', L('设备名', 'Device name'), d.form.peer, { auto: true, hint: L(`会在 ${esc(e.name)} 上新增这台设备；不用时在服务器上删掉它。`, `Adds this device to ${esc(e.name)}; remove it on the server when it’s no longer used.`) })}
          <div class="row-gap" style="align-items:flex-start;flex-wrap:wrap">${pseudoQr()}<pre class="wg" style="flex:1;min-width:220px">${esc(conf)}</pre></div>
          <p class="hint">${L('手机上的 WireGuard 扫码，或者导入这份文件。私钥只在这份配置里，关掉对话框后不会再显示。原型里用占位符代替真实密钥。', 'Scan it with WireGuard on a phone, or import the file. The private key exists only in this config and isn’t shown again after you close this dialog. This prototype shows placeholders instead of real keys.')}</p>
          <div class="cmdline"><code>${esc(`pvm exit client-config ${e.name} --output ${d.form.peer || 'device'}.conf`)}</code></div>`,
        foot: dlgBtn(L('关闭', 'Close'), 'dlg-close', 'btn--ghost') + dlgBtn(L('复制配置', 'Copy config'), 'wg-copy', '') + dlgBtn(L('保存为文件…', 'Save as a file…'), 'wg-save', 'btn--primary') };
    },
  },
  invite: {
    render: (d) => ({ title: L(`邀请别人使用 ${esc(d.args.exit)}`, `Invite someone to ${esc(d.args.exit)}`), icon: 'link', size: 'narrow',
      body: `<p>${L('对方在 PVM Desktop 里选“添加出口 → 用邀请加入”，粘贴这段邀请。邀请只能用一次。', 'They choose Add an exit → Join with an invite in PVM Desktop and paste this. An invite works once.')}</p>
        <div class="cmdline"><code style="flex:1">pvmx1:EXAMPLE-INVITE-0000</code></div>
        <p class="hint">${L('原型里显示的是示例邀请。真实邀请等同于一次性的密码，只通过可信的渠道发送。', 'This prototype shows a sample invite. A real invite is a one-time password; send it only over a channel you trust.')}</p>
        <div class="cmdline"><code>${esc(`pvm exit invite ${d.args.exit}`)}</code></div>`,
      foot: dlgBtn(L('关闭', 'Close'), 'dlg-close', 'btn--ghost') + dlgBtn(L('复制邀请', 'Copy invite'), 'invite-copy', 'btn--primary') }),
  },

  /* --- Mihomo chain --- */
  chain: {
    init: (d) => { d.form.hops = getExit(d.args.exit).chain.slice(); d.form.add = ''; },
    live: true,
    render: (d) => {
      const e = getExit(d.args.exit);
      const hops = d.form.hops;
      const avail = e.nodes.map((n) => n.n).filter((n) => !hops.includes(n));
      return { title: L(`编辑 ${esc(e.name)} 的链路`, `Edit the chain of ${esc(e.name)}`), icon: 'route',
        body: `<p class="hint">${L('流量按顺序经过这些节点，最后一个是出口。只有一个节点时就是直接用它。', 'Traffic passes these nodes in order; the last one is the exit. With one node, it is used directly.')}</p>
          <ol class="hop-list" style="list-style:none;margin:0;padding:0">${hops.map((n, i) => `<li class="hop-row"><span class="role">${i === hops.length - 1 ? L('出口', 'Exit') : L(`中转 ${i + 1}`, `Relay ${i + 1}`)}</span><span class="grow">${esc(n)}${n === e.missing ? ` <span class="chip chip--warn">${L('不在订阅中', 'gone from the subscription')}</span>` : ''}</span>
            <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="hop-move" data-id="${i}" data-dir="-1" ${i === 0 ? 'disabled' : ''} aria-label="${esc(L(`上移 ${n}`, `Move ${n} up`))}">${ic('arrowUp')}</button>
            <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="hop-move" data-id="${i}" data-dir="1" ${i === hops.length - 1 ? 'disabled' : ''} aria-label="${esc(L(`下移 ${n}`, `Move ${n} down`))}">${ic('arrowDown')}</button>
            <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="hop-rm" data-id="${i}" ${hops.length === 1 ? 'disabled' : ''} aria-label="${esc(L(`移除 ${n}`, `Remove ${n}`))}">${ic('cross')}</button></li>`).join('')}</ol>
          <div class="row-gap"><select class="select" style="width:auto;flex:1" data-c="dlg" data-key="add" data-k="dlg-add" aria-label="${L('要添加的节点', 'Node to add')}">${opt('', L('选一个节点…', 'Choose a node…'), d.form.add)}${avail.map((n) => opt(n, n, d.form.add)).join('')}</select>${btn(L('加到最前面（中转）', 'Add first (as a relay)'), 'hop-add', { cls: 'btn--sm', dis: !d.form.add })}</div>
          <div class="cmdline"><code>${esc(`pvm exit set ${e.name} --chain "${hops.join(',')}"`)}</code></div>`,
        foot: cancelBtn() + dlgBtn(L('保存链路', 'Save chain'), 'dlg-ok', 'btn--primary', JSON.stringify(hops) === JSON.stringify(e.chain) ? 'disabled' : '') };
    },
    ok: (d) => {
      const e = getExit(d.args.exit);
      const hops = d.form.hops.slice();
      closeDlg();
      quickTask([`更新 ${e.name} 的链路`, `Update the chain of ${e.name}`], { type: 'exit', id: e.name }, [`pvm exit set ${e.name} --chain "${hops.join(',')}"`], [['应用链路', 'Applying the chain', 800, [`chain: ${hops.join(' -> ')}`]], ['检查连接', 'Checking the connection', 700, ['ok']]], () => {
        e.chain = hops;
        if (e.missing && !hops.includes(e.missing)) e.missing = null;
        toast(L(`${e.name} 现在走 ${hops.join(' → ')}`, `${e.name} now goes ${hops.join(' → ')}`));
      });
    },
  },

  /* --- delete an exit --- */
  rmExit: {
    init: (d) => { d.form.to = 'noexit'; },
    render: (d) => {
      const e = getExit(d.args.exit);
      const dd = D();
      const u = exitUsers(e.name);
      const isDef = dd.defaultExit === e.name;
      const own = dd.vms.filter((v) => v.route === e.name);
      const ruled = u.rg.length > 0;
      const used = isDef || own.length || ruled;
      const running = own.filter((v) => v.state === 'running' || v.state === 'starting').map((v) => v.name);
      const host = e.server ? e.server.split(':')[0] : '';
      const what = e.kind === 'pvm' ? L(`会在 ${esc(host)} 上撤销这台电脑的 peer 和 token。`, `Revokes this host’s peer and token on ${esc(host)}.`) : e.kind === 'warp' ? L('会删除这台电脑在 Cloudflare 注册的 WARP 设备。', 'Deletes the WARP device this host registered with Cloudflare.') : e.src && e.src.type === 'sub' ? L('订阅链接和节点设置会从本机删除。', 'The subscription link and node settings are removed from this host.') : L('导入的配置和节点设置会从本机删除。', 'The imported config and node settings are removed from this host.');
      /* pvm refuses, before it changes anything, while an exit group has the
         exit or a legacy rule names it; the rules of rule groups move with
         the VMs */
      const blocked = u.groups.length || u.legacy.length;
      const refusal = [
        u.groups.length && notice('warn', 'alert', L(`它是出口组 ${esc(u.groups.join('、'))} 的成员。请先把它移出出口组，或删除出口组；出口组里还有它时，pvm 不会删除它。`, `It is a member of exit group ${esc(u.groups.join(', '))}. Take it out of the group or delete the group first; pvm does not delete an exit a group still has.`),
          u.groups.map((g) => btn(L(`打开出口组 ${esc(g)}`, `Open exit group ${esc(g)}`), 'open-group', { id: g, cls: 'btn--sm' })).join('')),
        u.legacy.length && legacyRefusal(u),
      ].filter(Boolean).join('');
      return { title: L(`删除 ${esc(e.name)}？`, `Delete ${esc(e.name)}?`), icon: 'trash', danger: true, size: 'narrow',
        body: blocked ? `<p>${what}</p>${refusal}<p class="hint">${usedLine(e.name)}</p>` : `<p>${what}</p>
          ${used ? `${u.vms.length || ruled ? `<p>${usedLine(e.name)}${L('。', '.')}</p>` : ''}${isDef ? `<p>${L('它是默认出口。', 'It is the default exit.')}</p>` : ''}
            <div class="field"><label for="f-rto">${L('它们改用', 'Move them to')}</label><select id="f-rto" class="select" data-c="dlg" data-key="to" data-k="dlg-to">${routeOpts(routeChoices({ skip: e.name, ruleGroups: !ruled }), d.form.to)}</select><span class="hint">${L('选“不联网”，虚拟机不会悄悄改用本机网络上网。', 'With noexit, VMs never quietly fall back to this host’s network.')}${ruled ? ` ${L('规则不能把流量发往规则组，所以这里不列出规则组。', 'A rule cannot send traffic to a rule group, so rule groups are not offered here.')}` : ''}</span></div>
            ${directNote(d.form.to)}
            ${running.length ? notice('warn', 'warning', L(`运行中的虚拟机会重启以更换出口：${esc(running.join('、'))}。`, `Running VMs restart to change their exit: ${esc(running.join(', '))}.`)) : ''}` : `<p class="hint">${L('没有虚拟机或规则在用它。', 'No VM or rule uses it.')}</p>`}
          <div class="cmdlines">${rmExitCmds(e, d.form.to).map((c) => `<code>${esc(c)}</code>`).join('')}</div>`,
        foot: cancelBtn() + dlgBtn(L(`删除 ${esc(e.name)}`, `Delete ${esc(e.name)}`), 'dlg-ok', 'btn--danger', blocked ? 'disabled' : '') };
    },
    ok: (d) => {
      const e = getExit(d.args.exit);
      const u = exitUsers(e.name);
      if (u.groups.length || u.legacy.length) return;
      const to = d.form.to;
      const isDef = D().defaultExit === e.name;
      const cmds = rmExitCmds(e, to);
      closeDlg();
      quickTask([`删除出口 ${e.name}`, `Delete exit ${e.name}`], { type: 'exit', id: e.name }, cmds, [['改用其他出口', 'Moving users to another exit', 700, ['routes updated']], [e.kind === 'pvm' ? '在服务器上撤销' : '清理', e.kind === 'pvm' ? 'Revoking on the server' : 'Cleaning up', 900, [`exit "${e.name}" removed`]]], () => {
        const dd = D();
        if (isDef) dd.defaultExit = to;
        dd.vms.forEach((v) => { if (v.route === e.name) v.route = to; });
        dd.ruleGroups.forEach((rg) => { rg.rules = movedRules(rg.rules, e.name, to); });
        dd.exits = dd.exits.filter((x) => x.name !== e.name);
        S.ui.rulesDrafts = {};
        S.ui.exitSel = dd.exits[0] ? dd.exits[0].name : 'direct';
        toast(L(`出口 ${e.name} 已删除`, `Exit ${e.name} deleted`));
      });
    },
  },

  /* --- release notes --- */
  release: {
    render: () => ({ title: L(`PVM ${esc(D().update)} 有什么新东西`, `What’s new in PVM ${esc(D().update)}`), icon: 'sparkle',
      body: `<ul class="notes">
          <li>${L('<b>应用菜单</b>：所有虚拟机的图形程序集中在一处，标题栏左上角和托盘都能打开；可以加桌面快捷方式。', '<b>App menu</b>: graphical programs from every VM in one place, from the title bar or the tray; add desktop shortcuts.')}</li>
          <li>${L('<b>启动卡片</b>：从快捷方式打开程序时不弹主窗口，只显示进度小卡片。', '<b>Launch card</b>: opening from a shortcut shows a small progress card instead of the main window.')}</li>
          <li>${L('<b>出口详情</b>：IP 漂移保护、导出 WireGuard 配置、Mihomo 订阅和链路、路由规则编辑。', '<b>Exit details</b>: IP drift protection, WireGuard export, Mihomo subscriptions and chains, a routing rule editor.')}</li>
          <li>${L('<b>虚拟机详情</b>：快照、端口映射、挂载、应用和高级设置分成标签。', '<b>VM details</b>: tabs for snapshots, port maps, mounts, apps and advanced settings.')}</li>
          <li>${L('<b>诊断</b>：一键检查，导出打码的诊断包。', '<b>Diagnostics</b>: one-click checks and a redacted diagnostics bundle.')}</li>
          <li>${L('<b>镜像</b>：按版本列出黄金镜像和基础镜像、哪些虚拟机在用，可以重新制作、设为默认、清理不用的版本。', '<b>Images</b>: golden and base images by version with the VMs that use them; bake again, set the default, clean up unused versions.')}</li>
          <li>${L('<b>从资源管理器新建工作区</b>：右键一个文件夹，选“创建 PVM 工作区”。', '<b>Workspaces from Explorer</b>: right-click a folder and choose “Create PVM workspace”.')}</li>
        </ul><p class="hint">${L('在“设置 › 更新”里下载这一版的安装包，校验后安装。', 'Download this release’s installer in Settings › Updates, where it is checked and installed.')}</p>`,
      foot: dlgBtn(L('稍后', 'Later'), 'dlg-close', 'btn--ghost') + dlgBtn(L('去更新', 'Go to Updates'), 'dlg-ok', 'btn--primary') }),
    ok: () => {
      closeDlg();
      goView('settings');
      /* scrolls the window's own page, not the desktop around it */
      const u = $('#updates');
      const m = $('#main');
      if (u) m.scrollTop += u.getBoundingClientRect().top - m.getBoundingClientRect().top - 12;
    },
  },

  /* --- diagnostics bundle --- */
  diagExport: {
    init: (d) => { d.form.logs = true; },
    render: (d) => ({ title: L('导出诊断包', 'Export a diagnostics bundle'), icon: 'download', size: 'narrow',
      body: `<p>${L('诊断包里有：版本和设置、检查结果、最近的任务和日志。', 'The bundle holds versions and settings, check results, and recent tasks and logs.')}</p>
        ${notice('info', 'shield', L('token、密钥、订阅链接和 IP 地址会被打码，只留下类型和长度。', 'Tokens, keys, subscription links and IP addresses are masked; only their kind and length remain.'))}
        <label class="check"><input type="checkbox" data-c="dlg" data-key="logs" data-k="dlg-logs" ${d.form.logs ? 'checked' : ''}><span>${L('包含守护进程和网关的实时状态', 'Include live daemon and gateway state')}<small>${L('同样打码。关掉后只打包本机上的文件（--offline）。', 'Masked the same way. Off packs only files on this host (--offline).')}</small></span></label>
        <div class="cmdline"><code>pvm diag pvm-diag-20261204.zip${d.form.logs ? '' : ' --offline'}</code></div>`,
      foot: cancelBtn() + dlgBtn(L('导出诊断包', 'Export bundle'), 'dlg-ok', 'btn--primary') }),
    ok: (d) => {
      closeDlg();
      quickTask(['导出诊断包', 'Export diagnostics'], { type: 'diag', id: 'export' }, [`pvm diag pvm-diag-20261204.zip${d.form.logs ? '' : ' --offline'}`], [['收集版本和设置', 'Collecting versions and settings', 600, ['ok']], ['收集日志', 'Collecting logs', 900, ['ok']], ['打码', 'Masking secrets', 600, ['masked 3 tokens, 1 link, 9 addresses']], ['打包', 'Packing', 400, ['wrote pvm-diag-20261204.zip']]], () => toast(L('诊断包已保存到“下载”文件夹（演示）', 'Saved to Downloads (demo)')));
    },
  },

  /* --- workspaces --- */
  ws: {
    /* a folder from Explorer comes as host, and names the workspace */
    init: (d) => { const vmn = d.args.vm || (D().vms[0] || {}).name; Object.assign(d.form, { id: d.args.host ? wsIdFor(d.args.host) : 'my-docs', vm: vmn, mode: 'mount', host: d.args.host || 'D:\\work\\my-docs' }); },
    live: true,
    render: (d) => {
      const f = d.form;
      const v = getVm(f.vm);
      const dup = D().ws.some((w) => w.id === f.id);
      const bad = !/^[a-z][a-z0-9-]{0,30}$/.test(f.id || '');
      const modes = [['mount', L('挂载', 'Mount'), L('虚拟机直接读写这个文件夹，两边实时一致。', 'The VM reads and writes the folder directly; both sides stay live.')], ['sync', L('同步', 'Sync'), L('虚拟机里有一份副本，推送和拉取时合并改动。适合跑得快的构建。', 'The VM keeps a copy; push and pull merge changes. Good for fast builds.')], ['copy', L('复制', 'Copy'), L('复制一份进虚拟机，之后用拉取取回结果。', 'Copies the folder in; pull brings results back.')]];
      return { title: L('新建工作区', 'New workspace'), icon: 'folder', size: 'wide',
        body: `<div class="form-grid">${fld('id', L('名称', 'Name'), f.id, { auto: true })}<div class="field"><label for="f-wvm">${L('虚拟机', 'VM')}</label><select id="f-wvm" class="select" data-c="dlg" data-key="vm" data-k="dlg-vm">${D().vms.map((x) => opt(x.name, x.name, f.vm)).join('')}</select></div></div>
          ${f.id && (bad || dup) ? `<span class="err">${dup ? L('已经有同名工作区。', 'A workspace with this name exists.') : L('只能用小写字母、数字和连字符。', 'Lowercase letters, digits and hyphens only.')}</span>` : ''}
          <div class="form-stack" role="radiogroup" aria-label="${L('方式', 'Mode')}">${modes.map(([val, t, h]) => `<label class="radio-card"><input type="radio" name="wsmode" value="${val}" data-c="dlg" data-key="mode" data-k="dlg-mode-${val}" ${f.mode === val ? 'checked' : ''}><span><b>${t}</b><span class="hint">${h}</span></span></label>`).join('')}</div>
          <div class="field"><label for="f-host">${L('主机文件夹', 'Host folder')}</label><div class="row-gap"><input id="f-host" class="input input--mono" style="flex:1" data-i="dlg" data-key="host" data-k="dlg-host" value="${esc(f.host)}" spellcheck="false">${btn(L('浏览…', 'Browse…'), 'ws-browse', { cls: 'btn--sm' })}</div><span class="hint">${L(`在 ${esc(f.vm || '…')} 里是 /workspace/${esc(f.id || '…')}`, `In ${esc(f.vm || '…')}: /workspace/${esc(f.id || '…')}`)}</span></div>
          <div class="cmdline"><code>${esc(`pvm workspace create ${f.id || '…'} ${f.vm} --mode ${f.mode} --path ${f.host}`)}</code></div>`,
        foot: cancelBtn() + dlgBtn(L('创建工作区', 'Create workspace'), 'dlg-ok', 'btn--primary', bad || dup || !f.host ? 'disabled' : '') };
    },
    ok: (d) => {
      const f = { ...d.form };
      const v = getVm(f.vm);
      closeDlg();
      S.ui.view = 'ws';
      quickTask([`新建工作区 ${f.id}`, `New workspace ${f.id}`], { type: 'ws', id: f.id }, [`pvm workspace create ${f.id} ${f.vm} --mode ${f.mode} --path ${f.host}`], [['准备文件夹', 'Preparing the folder', 600, ['ok']], [f.mode === 'mount' ? '挂载' : '复制文件', f.mode === 'mount' ? 'Mounting' : 'Copying files', 1100, ['done']]], () => {
        D().ws.push({ id: f.id, vm: f.vm, mode: f.mode, host: f.host, guest: `/workspace/${f.id}`, last: f.mode === 'mount' ? null : ['刚刚', 'just now'] });
        toast(L(`工作区 ${f.id} 建好了`, `Workspace ${f.id} created`));
      });
      renderAll();
    },
  },
  rmWs: {
    init: (d) => { d.form.guest = false; },
    render: (d) => {
      const w = D().ws.find((x) => x.id === d.args.ws);
      return { title: L(`删除工作区 ${esc(w.id)}？`, `Delete workspace ${esc(w.id)}?`), icon: 'trash', danger: true, size: 'narrow',
        body: `<p>${L(`主机文件夹 ${esc(w.host)} 不会被删除。`, `The host folder ${esc(w.host)} is not deleted.`)}</p>
          ${w.mode !== 'mount' ? `<label class="check"><input type="checkbox" data-c="dlg" data-key="guest" data-k="dlg-guest" ${d.form.guest ? 'checked' : ''}><span>${L(`同时删除 ${esc(w.vm)} 里的副本`, `Also delete the copy in ${esc(w.vm)}`)}<small>${L('还没拉取回来的改动会丢失。', 'Changes not pulled back yet are lost.')}</small></span></label>` : ''}
          <div class="cmdline"><code>${esc(`pvm workspace rm ${w.id}${d.form.guest ? ' --delete-guest' : ''} -y`)}</code></div>`,
        foot: cancelBtn() + dlgBtn(L(`删除工作区 ${esc(w.id)}`, `Delete workspace ${esc(w.id)}`), 'dlg-ok', 'btn--danger') };
    },
    ok: (d) => {
      const id = d.args.ws;
      const g = d.form.guest;
      closeDlg();
      quickTask([`删除工作区 ${id}`, `Delete workspace ${id}`], { type: 'ws', id }, [`pvm workspace rm ${id}${g ? ' --delete-guest' : ''} -y`], [['删除', 'Deleting', 800, ['removed']]], () => { D().ws = D().ws.filter((w) => w.id !== id); toast(L(`工作区 ${id} 已删除`, `Workspace ${id} deleted`)); });
    },
  },
  mount: {
    init: (d) => { const v = getVm(d.args.vm); Object.assign(d.form, { host: 'D:\\work\\data', guest: `/home/${v.user}/data`, ro: false }); },
    render: (d) => ({ title: L(`给 ${esc(d.args.vm)} 挂载文件夹`, `Mount a folder into ${esc(d.args.vm)}`), icon: 'folder',
      body: `${fld('host', L('主机文件夹', 'Host folder'), d.form.host, { mono: true, auto: true })}${fld('guest', L('虚拟机里的路径', 'Path in the VM'), d.form.guest, { mono: true })}
        <label class="check"><input type="checkbox" data-c="dlg" data-key="ro" data-k="dlg-ro" ${d.form.ro ? 'checked' : ''}><span>${L('只读', 'Read-only')}</span></label>
        <div class="cmdline"><code>${esc(`pvm mount ${d.args.vm}${d.form.ro ? ' --read-only' : ''} ${d.form.host}:${d.form.guest}`)}</code></div>`,
      foot: cancelBtn() + dlgBtn(L('挂载', 'Mount'), 'dlg-ok', 'btn--primary') }),
    live: true,
    ok: (d) => {
      const f = { ...d.form };
      const v = getVm(d.args.vm);
      closeDlg();
      quickTask([`挂载到 ${v.name}`, `Mount into ${v.name}`], { type: 'vm', id: v.name }, [`pvm mount ${v.name}${f.ro ? ' --read-only' : ''} ${f.host}:${f.guest}`], [['挂载', 'Mounting', 900, [`mounted ${f.guest}`]]], () => toast(L(`已挂载到 ${v.name}:${f.guest}`, `Mounted at ${v.name}:${f.guest}`)));
    },
  },

  /* --- QEMU --- */
  rmBuild: confirmDlg({
    title: (d) => L(`删除 QEMU ${esc(d.args.tag)}？`, `Delete QEMU ${esc(d.args.tag)}?`),
    body: (d) => `<p>${L('没有虚拟机在用它。需要时可以再装。', 'No VM uses it. You can install it again when needed.')}</p><div class="cmdline"><code>${esc(`pvm qemu rm ${d.args.tag} -y`)}</code></div>`,
    ok: (d) => L(`删除 QEMU ${esc(d.args.tag)}`, `Delete QEMU ${esc(d.args.tag)}`),
    run: (d) => {
      const tag = d.args.tag;
      closeDlg();
      quickTask([`删除 QEMU ${tag}`, `Delete QEMU ${tag}`], { type: 'qemu', id: 'install' }, [`pvm qemu rm ${tag} -y`], [['删除', 'Deleting', 700, ['removed']]], () => { D().builds = D().builds.filter((b) => b.tag !== tag); toast(L(`QEMU ${tag} 已删除`, `QEMU ${tag} deleted`)); });
    },
  }),
  /* --- an exit group: its members in failover order --- */
  group: {
    init: (d) => { const g = getGroup(d.args.group); Object.assign(d.form, { name: g ? g.name : '', members: g ? g.members.slice() : [], add: '' }); },
    live: true,
    render: (d) => {
      const g = getGroup(d.args.group);
      const f = d.form;
      const exits = D().exits;
      const avail = exits.filter((e) => !f.members.includes(e.name));
      const rows = f.members.map((m, i) => {
        const e = getExit(m);
        return `<li class="hop-row" data-member="${esc(m)}"><button type="button" class="grip" data-a="noop" aria-label="${esc(L(`${m}，拖动排序；也可以用右边的上移、下移`, `${m}; drag to reorder, or use move up and down`))}">${ic('grip')}</button><span class="role">${memberRole(i)}</span><span class="grow">${esc(m)} <span class="member-kind">${e ? kindLabel(e.kind) : ''}</span></span>
          <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="gm-move" data-id="${i}" data-dir="-1" data-k="gm-up-${esc(m)}" ${i === 0 ? 'disabled' : ''} aria-label="${esc(L(`上移 ${m}`, `Move ${m} up`))}">${ic('arrowUp')}</button>
          <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="gm-move" data-id="${i}" data-dir="1" data-k="gm-dn-${esc(m)}" ${i === f.members.length - 1 ? 'disabled' : ''} aria-label="${esc(L(`下移 ${m}`, `Move ${m} down`))}">${ic('arrowDown')}</button>
          <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="gm-rm" data-id="${i}" data-k="gm-rm-${esc(m)}" aria-label="${esc(L(`移除 ${m}`, `Remove ${m}`))}">${ic('cross')}</button></li>`;
      }).join('');
      const note = !exits.length ? L('请先添加出口；出口组由出口组成。', 'Add an exit first; a group is made of exits.') : !f.members.length ? L('至少添加一个出口。', 'Add at least one exit.') : !avail.length ? L('所有出口都已在组里。', 'Every exit is in the group.') : '';
      const unchanged = g && JSON.stringify(f.members) === JSON.stringify(g.members);
      return { title: g ? L(`编辑出口组 ${esc(g.name)}`, `Edit exit group ${esc(g.name)}`) : L('新建出口组', 'New exit group'), icon: 'layers',
        body: `${g ? '' : fld('name', L('出口组名称', 'Group name'), f.name, { mono: true, ph: 'my-group', hint: L('字母、数字、- 和 _，以字母开头。', 'Letters, digits, - and _, starting with a letter.'), desc: true, auto: true })}
          <div class="field"><span class="flabel" id="gm-label">${L('成员', 'Members')}</span>
            ${f.members.length ? `<ol class="hop-list" id="memberList" aria-labelledby="gm-label" style="list-style:none;margin:0;padding:0">${rows}</ol>` : ''}
            ${note ? `<p class="hint" style="margin:0">${note}</p>` : ''}
            <div class="row-gap"><select class="select" style="width:auto;flex:1" data-c="dlg" data-key="add" data-k="dlg-add" aria-label="${L('要添加的出口', 'Exit to add')}" ${avail.length ? '' : 'disabled'}>${opt('', L('选择出口…', 'Choose an exit…'), f.add)}${avail.map((e) => opt(e.name, `${e.name} · ${kindLabel(e.kind)}`, f.add)).join('')}</select>${btn(L('添加', 'Add'), 'gm-add', { cls: 'btn--sm', icon: 'plus', dis: !f.add, k: 'gm-add' })}</div>
            <span class="hint">${L('按切换顺序排列，第一个是首选。', 'In failover order; the first is the primary.')}</span></div>
          <p class="hint">${groupText()}</p>
          <div class="cmdline"><code id="grpPrev">${esc(`pvm exit group set ${(g ? g.name : f.name.trim()) || '<name>'} ${f.members.join(' ')}`)}</code></div>`,
        foot: cancelBtn() + dlgBtn(g ? L('保存出口组', 'Save group') : L('创建出口组', 'Create group'), 'dlg-ok', 'btn--primary', !f.members.length || unchanged ? 'disabled' : '') };
    },
    onInput: (d) => { const p = $('#grpPrev'); if (p) p.textContent = `pvm exit group set ${d.form.name.trim() || '<name>'} ${d.form.members.join(' ')}`; },
    ok: (d) => {
      const g = getGroup(d.args.group);
      const name = g ? g.name : d.form.name.trim();
      if (!g && !fieldError('name', routeNameError(name))) { $('#f-name').focus(); return; }
      const members = d.form.members.slice();
      closeDlg();
      quickTask([`保存出口组 ${name}`, `Save exit group ${name}`], { type: 'exit', id: name }, [`pvm exit group set ${name} ${members.join(' ')}`], [['保存', 'Saving', 600, [`exit group ${name} -> ${members.join(' -> ')}`]]], () => {
        if (g) g.members = members;
        else {
          D().exitGroups.push({ name, members });
          S.ui.exitsTab = 'exits';
          S.ui.exitSel = name;
        }
        toast(L(`出口组 ${name}：${members.join(' → ')}`, `Exit group ${name}: ${members.join(' → ')}`), { icon: 'layers' });
      });
      renderAll();
    },
  },
  rmGroup: {
    init: (d) => { d.form.to = 'noexit'; },
    render: (d) => {
      const g = getGroup(d.args.group);
      const dd = D();
      const u = exitUsers(g.name);
      const isDef = dd.defaultExit === g.name;
      const own = dd.vms.filter((v) => v.route === g.name);
      const used = isDef || own.length || u.rg.length;
      const running = own.filter((v) => v.state === 'running' || v.state === 'starting').map((v) => v.name);
      /* pvm refuses to delete a group a legacy rule names; the removal moves
         the routes and the rules of rule groups */
      const body = u.legacy.length ? `${legacyRefusal(u)}<p class="hint">${usedLine(g.name)}</p>`
        : used ? `<p>${usedLine(g.name)}${isDef ? L('；它是默认路由', '; it is the default route') : ''}${L('。', '.')}</p>
          <div class="field"><label for="f-gto">${L('它们改用', 'Move them to')}</label><select id="f-gto" class="select" data-c="dlg" data-key="to" data-k="dlg-to">${routeOpts(routeChoices({ skip: g.name, ruleGroups: !u.rg.length }), d.form.to)}</select><span class="hint">${L('选“不联网”，虚拟机不会悄悄改用本机网络上网。', 'With noexit, VMs never quietly fall back to this host’s network.')}${u.rg.length ? ` ${L('规则不能把流量发往规则组，所以这里不列出规则组。', 'A rule cannot send traffic to a rule group, so rule groups are not offered here.')}` : ''}</span></div>
          ${directNote(d.form.to)}
          ${running.length ? notice('warn', 'warning', L(`运行中的虚拟机会重启以更换出口：${esc(running.join('、'))}。`, `Running VMs restart to change their exit: ${esc(running.join(', '))}.`)) : ''}
          <div class="cmdlines">${rmGroupCmds(g, d.form.to).map((c) => `<code>${esc(c)}</code>`).join('')}</div>`
          : `<p class="hint">${L('没有虚拟机或规则在用它。', 'No VM or rule uses it.')}</p><div class="cmdlines"><code>${esc(`pvm exit group rm ${g.name}`)}</code></div>`;
      return { title: L(`删除出口组 ${esc(g.name)}？`, `Delete exit group ${esc(g.name)}?`), icon: 'trash', danger: true, size: 'narrow',
        body: `<p>${L('成员出口会保留。', 'The member exits stay.')}</p>${body}`,
        foot: cancelBtn() + dlgBtn(L(`删除 ${esc(g.name)}`, `Delete ${esc(g.name)}`), 'dlg-ok', 'btn--danger', u.legacy.length ? 'disabled' : '') };
    },
    ok: (d) => {
      const g = getGroup(d.args.group);
      if (exitUsers(g.name).legacy.length) return;
      const to = d.form.to;
      const cmds = rmGroupCmds(g, to);
      closeDlg();
      quickTask([`删除出口组 ${g.name}`, `Remove exit group ${g.name}`], { type: 'exit', id: g.name }, cmds, cmds.map((c) => [c.includes(' rm ') ? '删除出口组' : '改用其他路由', c.includes(' rm ') ? 'Removing the group' : 'Moving a user', 400, ['ok']]), () => {
        const dd = D();
        if (dd.defaultExit === g.name) dd.defaultExit = to;
        dd.vms.forEach((v) => { if (v.route === g.name) v.route = to; });
        dd.ruleGroups.forEach((rg) => { rg.rules = movedRules(rg.rules, g.name, to); });
        dd.exitGroups = dd.exitGroups.filter((x) => x !== g);
        S.ui.rulesDrafts = {};
        S.ui.exitSel = dd.exits[0] ? dd.exits[0].name : 'direct';
        toast(L(`出口组 ${g.name} 已删除`, `Exit group ${g.name} deleted`));
      });
      renderAll();
    },
  },

  /* --- rule groups --- */
  newRuleGroup: {
    init: (d) => { d.form.name = ''; },
    render: (d) => ({ title: L('新建规则组', 'New rule group'), icon: 'rows', size: 'narrow',
      body: `<p class="hint">${L('新建的规则组是空的，会拦截全部流量；先添加规则，再让虚拟机走它。', 'It starts empty and blocks everything; add its rules, then route VMs through it.')}</p>
        ${fld('name', L('规则组名称', 'Group name'), d.form.name, { mono: true, ph: 'my-rules', hint: L('字母、数字、- 和 _，以字母开头。', 'Letters, digits, - and _, starting with a letter.'), desc: true, auto: true })}
        <div class="cmdline"><code id="rgPrev">${esc(`pvm route group create ${d.form.name.trim() || '<name>'}`)}</code></div>`,
      foot: cancelBtn() + dlgBtn(L('创建规则组', 'Create group'), 'dlg-ok', 'btn--primary') }),
    onInput: (d) => { const p = $('#rgPrev'); if (p) p.textContent = `pvm route group create ${d.form.name.trim() || '<name>'}`; },
    ok: (d) => {
      const name = d.form.name.trim();
      if (!fieldError('name', routeNameError(name))) { $('#f-name').focus(); return; }
      closeDlg();
      quickTask([`创建规则组 ${name}`, `Create rule group ${name}`], { type: 'exit', id: name }, [`pvm route group create ${name}`], [['创建', 'Creating', 500, [`created rule group ${name}`]]], () => {
        D().ruleGroups.push({ name, rules: [] });
        S.ui.exitsTab = 'rules';
        S.ui.ruleSel = name;
        toast(L(`规则组 ${name} 已创建`, `Rule group ${name} created`), { icon: 'rows' });
      });
      renderAll();
    },
  },
  rmRuleGroup: {
    init: (d) => { d.form.to = 'noexit'; },
    render: (d) => {
      const g = getRuleGroup(d.args.group);
      const dd = D();
      const users = dd.vms.filter((v) => vmExit(v) === g.name);
      const isDef = dd.defaultExit === g.name;
      const own = dd.vms.filter((v) => v.route === g.name);
      const used = isDef || own.length;
      const running = own.filter((v) => v.state === 'running' || v.state === 'starting').map((v) => v.name);
      return { title: L(`删除规则组 ${esc(g.name)}？`, `Delete rule group ${esc(g.name)}?`), icon: 'trash', danger: true, size: 'narrow',
        body: `<p>${L('它的规则会一起删除，出口不受影响。', 'Its rules are deleted with it. The exits stay.')}</p>
          ${used ? `<p>${esc(L(`虚拟机：${users.map((v) => v.name).join('、')}`, `VMs: ${users.map((v) => v.name).join(', ')}`))}${isDef ? L('；它是默认路由', '; it is the default route') : ''}${L('。', '.')}</p>
            <div class="field"><label for="f-rgto">${L('它们改用', 'Move them to')}</label><select id="f-rgto" class="select" data-c="dlg" data-key="to" data-k="dlg-to">${routeOpts(routeChoices({ skip: g.name }), d.form.to)}</select><span class="hint">${L('选“不联网”，虚拟机不会悄悄改用本机网络上网。', 'With noexit, VMs never quietly fall back to this host’s network.')}</span></div>
            ${directNote(d.form.to)}
            ${running.length ? notice('warn', 'warning', L(`运行中的虚拟机会重启以更换出口：${esc(running.join('、'))}。`, `Running VMs restart to change their exit: ${esc(running.join(', '))}.`)) : ''}`
            : `<p class="hint">${L('没有虚拟机走它。', 'No VM is routed through it.')}</p>`}
          <div class="cmdlines">${rmRuleGroupCmds(g, d.form.to).map((c) => `<code>${esc(c)}</code>`).join('')}</div>`,
        foot: cancelBtn() + dlgBtn(L(`删除 ${esc(g.name)}`, `Delete ${esc(g.name)}`), 'dlg-ok', 'btn--danger') };
    },
    ok: (d) => {
      const g = getRuleGroup(d.args.group);
      const to = d.form.to;
      const cmds = rmRuleGroupCmds(g, to);
      closeDlg();
      quickTask([`删除规则组 ${g.name}`, `Remove rule group ${g.name}`], { type: 'exit', id: g.name }, cmds, cmds.map((c) => [c.includes(' rm ') ? '删除规则组' : '改用其他路由', c.includes(' rm ') ? 'Removing the group' : 'Moving a user', 400, ['ok']]), () => {
        const dd = D();
        if (dd.defaultExit === g.name) dd.defaultExit = to;
        dd.vms.forEach((v) => { if (v.route === g.name) v.route = to; });
        dd.ruleGroups = dd.ruleGroups.filter((x) => x !== g);
        delete S.ui.rulesDrafts[g.name];
        S.ui.ruleSel = '';
        toast(L(`规则组 ${g.name} 已删除`, `Rule group ${g.name} deleted`));
      });
      renderAll();
    },
  },

  /* --- cancelling a create: the VM it made goes only when asked --- */
  cancelCreate: {
    render: (d) => {
      const t = D().tasks.find((x) => x.id === d.args.task);
      const name = t ? t.obj.id : '';
      /* the create may make the VM before it stops, so deleting is offered either way */
      return { title: L(`取消创建 ${esc(name)}？`, `Cancel creating ${esc(name)}?`), icon: 'stop', danger: true, size: 'narrow',
        body: `<p>${L('正在运行的这一步会停下，pvm 会丢掉这次创建的进度，之后不能再继续。', 'The step that runs now stops, and pvm forgets how far the creation got, so it cannot be resumed.')}</p>
          <label class="check"><input type="checkbox" data-c="dlg" data-key="del" data-k="dlg-del" ${d.form.del ? 'checked' : ''}><span>${L(`如果 ${esc(name)} 已经建出，同时删除它，连同磁盘、配置和分配的地址`, `Also delete ${esc(name)} if it was already made, with its disk, settings and addresses`)}</span></label>
          <div class="cmdline"><code>${esc(`pvm create --cancel ${name}${d.form.del ? ' --delete' : ''}`)}</code></div>`,
        foot: dlgBtn(L('不取消', 'Keep creating'), 'dlg-close', 'btn--ghost') + dlgBtn(d.form.del ? L(`取消并删除 ${esc(name)}`, `Cancel and delete ${esc(name)}`) : L('取消创建', 'Cancel creation'), 'dlg-ok', 'btn--danger') };
    },
    ok: (d) => { const t = D().tasks.find((x) => x.id === d.args.task); const del = !!d.form.del; closeDlg(); cancelCreate(t, del); },
  },
  cancelJob: {
    render: (d) => ({ title: L(`取消创建 ${esc(d.args.vm)}？`, `Cancel creating ${esc(d.args.vm)}?`), icon: 'trash', danger: true, size: 'narrow',
      body: `<p>${L('pvm 会丢掉这次创建的进度，之后不能再继续。', 'pvm forgets how far the creation got, so it cannot be resumed.')}</p>
        <p>${L(`<b>${esc(d.args.vm)}</b> 已经建好。除非同时删除，它会留在虚拟机列表里。`, `<b>${esc(d.args.vm)}</b> was already created. It stays in the VM list unless you delete it too.`)}</p>
        <label class="check"><input type="checkbox" data-c="dlg" data-key="del" data-k="dlg-del" ${d.form.del ? 'checked' : ''}><span>${L(`同时删除 ${esc(d.args.vm)}，连同它的磁盘和配置`, `Also delete ${esc(d.args.vm)}, with its disk and settings`)}</span></label>
        <div class="cmdline"><code>${esc(`pvm create --cancel ${d.args.vm}${d.form.del ? ' --delete' : ''}`)}</code></div>`,
      foot: dlgBtn(L('先保留', 'Keep it'), 'dlg-close', 'btn--ghost') + dlgBtn(d.form.del ? L(`取消并删除 ${esc(d.args.vm)}`, `Cancel and delete ${esc(d.args.vm)}`) : L('取消创建', 'Cancel creation'), 'dlg-ok', 'btn--danger') }),
    ok: (d) => { const j = getJob(d.args.vm); const del = !!d.form.del; closeDlg(); discardJob(j, del); },
  },

  /* --- the legacy global rules are only cleared, all at once --- */
  clearLegacy: {
    render: () => {
      const n = D().legacy.length;
      const blocks = D().legacy.filter((r) => r.to === 'noexit').map((r) => (r.type === 'any' ? '*' : r.value));
      return { title: L('清除旧的全局规则？', 'Clear the legacy global rules?'), icon: 'trash', danger: true, size: 'narrow',
        body: `<p>${L(`${n} 条规则会一次全部删除。之后，没有走规则组的虚拟机只按自己的路由转发。`, `${n === 1 ? 'The rule is' : `All ${n} rules are`} deleted at once. VMs not routed through a rule group then go by their own route only.`)}</p>
          ${blocks.length ? notice('warn', 'alert', L(`其中有规则正在拦截流量：${esc(blocks.join('、'))}。清除后，这些流量会按各虚拟机的路由发出去。`, `Some of them block traffic now: ${esc(blocks.join(', '))}. Once they are cleared, that traffic goes out through each VM’s route.`)) : ''}
          <p class="hint">${L('想保留某条规则的效果，先把它加进一个规则组，让相关虚拟机走这个规则组，再清除。', 'To keep what a rule does, add it to a rule group and route those VMs through the group before you clear.')}</p>
          <div class="cmdline"><code>pvm route legacy clear -y</code></div>`,
        foot: cancelBtn() + dlgBtn(L(`清除 ${n} 条规则`, `Clear ${n} rule${n === 1 ? '' : 's'}`), 'dlg-ok', 'btn--danger') };
    },
    ok: () => {
      const n = D().legacy.length;
      closeDlg();
      quickTask(['清除旧的全局规则', 'Clear the legacy global rules'], { type: 'rules', id: 'legacy' }, ['pvm route legacy clear -y'], [['清除', 'Clearing', 600, [`cleared ${n} legacy global rule(s)`]]], () => {
        D().legacy = [];
        S.ui.ruleSel = '';
        toast(L('旧的全局规则已清除', 'Legacy global rules cleared'), { icon: 'route' });
      });
      renderAll();
    },
  },

  /* --- upgrading the apps of a stopped VM starts it first --- */
  upgradeStart: {
    render: (d) => {
      const nm = `<b>${esc(d.args.vm)}</b>`;
      return { title: L(`先启动 ${esc(d.args.vm)}？`, `Start ${esc(d.args.vm)} first?`), icon: 'power', size: 'narrow',
        body: `<p>${d.args.all ? L(`${nm} 已停止。PVM Desktop 会先启动它，就绪后升级它的全部应用。`, `${nm} is stopped. PVM Desktop starts it, then upgrades all its apps once it is ready.`) : L(`${nm} 已停止。PVM Desktop 会先启动它，就绪后升级 ${esc(prog(d.args.ids[0]).name)}。`, `${nm} is stopped. PVM Desktop starts it, then upgrades ${esc(prog(d.args.ids[0]).name)} once it is ready.`)}</p>
          <p class="hint">${L('如果启动失败，或者期间虚拟机被停止，就不会升级。', 'If the start fails, or the VM is stopped meanwhile, nothing is upgraded.')}</p>`,
        foot: cancelBtn() + dlgBtn(L('启动并升级', 'Start and upgrade'), 'dlg-ok', 'btn--primary') };
    },
    ok: (d) => {
      const v = getVm(d.args.vm);
      closeDlg();
      const t = startVm(v);
      t.listeners.push((ev) => { if (ev === 'done') runUpgrade(v, d.args.ids, d.args.all); });
      renderAll();
    },
  },

  /* --- plugins --- */
  addSource: {
    init: (d) => { Object.assign(d.form, { name: '', link: '', key: '' }); },
    render: (d) => ({ title: L('添加来源', 'Add a source'), icon: 'link',
      body: `<p class="hint">${L('来源是一份用公钥签名的插件索引。添加后 pvm 会同步一次。', 'A source is an index of plugins, signed with its key. pvm syncs it once it is added.')}</p>
        ${fld('name', L('名称', 'Name'), d.form.name, { mono: true, ph: 'my-apps', hint: L('小写字母、数字和 -，最多 32 个字符。', 'Lowercase letters, digits and -, at most 32.'), desc: true, auto: true })}
        ${fld('link', L('索引链接', 'Index link'), d.form.link, { mono: true, ph: 'https://example.com/index.json', hint: L('它的 index.json 的 https:// 链接；pvm 会一并获取旁边的 index.json.sig。', 'The https:// link of its index.json; pvm fetches index.json.sig beside it.'), desc: true })}
        ${area('key', L('公钥', 'Public key'), d.form.key, L('给索引签名的 OpenSSH 公钥（ecdsa-sha2-nistp384、ecdsa-sha2-nistp521 或 ssh-ed25519）。', 'The OpenSSH public key that signs the index (ecdsa-sha2-nistp384, ecdsa-sha2-nistp521 or ssh-ed25519).'))}
        <div class="cmdline"><code id="srcPrev">${esc(srcCmd(d.form))}</code></div>`,
      foot: cancelBtn() + dlgBtn(L('添加来源', 'Add source'), 'dlg-ok', 'btn--primary') }),
    onInput: (d) => { const p = $('#srcPrev'); if (p) p.textContent = srcCmd(d.form); },
    ok: (d) => {
      const n = d.form.name.trim();
      const link = d.form.link.trim();
      const key = d.form.key.trim();
      const checks = [
        ['name', !/^[a-z0-9][a-z0-9-]{0,31}$/.test(n) ? L('只能使用小写字母、数字和 -，以字母或数字开头，最多 32 个字符。', 'Use lowercase letters, digits and -, starting with a letter or digit, at most 32 characters.') : D().sources.some((s) => s.name === n) ? L(`名为 ${n} 的来源已存在。`, `A source named ${n} already exists.`) : ''],
        ['link', /^https:\/\/\S+$/.test(link) ? '' : L('请输入以 https:// 开头的链接。', 'Enter a link that starts with https://.')],
        ['key', !key ? L('请粘贴来源的公钥。', 'Paste the public key of the source.') : KEY_RE.test(key) ? '' : L('请粘贴一个 OpenSSH 公钥，类型为 ecdsa-sha2-nistp384、ecdsa-sha2-nistp521 或 ssh-ed25519。', 'Paste one OpenSSH public key of type ecdsa-sha2-nistp384, ecdsa-sha2-nistp521 or ssh-ed25519.')],
      ];
      const bad = checks.filter(([k, text]) => !fieldError(k, text));
      if (bad.length) { $(`#f-${bad[0][0]}`).focus(); return; }
      closeDlg();
      /* a source lists its apps once it is synced */
      quickTask([`添加来源 ${n}`, `Add app source ${n}`], { type: 'source', id: n }, [srcCmd(d.form), `pvm app source sync ${n}`],
        [['添加来源', 'Adding the source', 500, [`added source ${n}`]], ['同步', 'Syncing', 900, ['fetched index.json and index.json.sig', 'signature ok', `${n}: 1 app`]]], () => {
          D().sources.push({ name: n, host: link.replace(/^https:\/\//, '').split('/')[0], builtin: false, apps: 1, synced: ['刚刚', 'just now'], fp: 'SHA256:ExampleOnlyNotARealFingerprintNew000000000000', err: '' });
          toast(L(`来源 ${n} 已添加并同步`, `Added and synced the source ${n}`), { icon: 'link' });
        });
      renderAll();
    },
  },
  rmSource: confirmDlg({
    title: (d) => L(`移除来源 ${esc(d.args.source)}？`, `Remove the source ${esc(d.args.source)}?`),
    body: (d) => {
      const s = D().sources.find((x) => x.name === d.args.source);
      return `<p>${L('pvm 会丢掉它的索引，不再列出它的应用。从它安装的插件，以及装有它的应用的虚拟机，都不受影响。', 'pvm forgets its index and stops listing its apps. Plugins installed from it, and VMs that have its apps, stay.')}</p>
        ${s && s.builtin ? `<p class="hint">${L('这是 pvm 自己的来源：要再次列出它的应用，需要用名称 official 及其链接和公钥重新添加。', 'It is pvm’s own source: to list its apps again, add it back by the name official, with its link and key.')}</p>` : ''}
        <div class="cmdline"><code>${esc(`pvm app source rm ${d.args.source}`)}</code></div>`;
    },
    ok: () => L('移除来源', 'Remove source'),
    run: (d) => {
      const name = d.args.source;
      closeDlg();
      quickTask([`移除来源 ${name}`, `Remove app source ${name}`], { type: 'source', id: name }, [`pvm app source rm ${name}`], [['移除', 'Removing', 500, [`removed source ${name}`]]], () => {
        const dd = D();
        dd.sources = dd.sources.filter((s) => s.name !== name);
        dd.plugins = dd.plugins.filter((p) => p.origin !== `source:${name}` || p.installed);
        toast(L(`来源 ${name} 已移除`, `Removed the source ${name}`));
      });
      renderAll();
    },
  }),
  rmPlugin: confirmDlg({
    title: (d) => L(`移除 ${esc(getPlugin(d.args.plugin).name)} 的插件？`, `Remove the plugin of ${esc(getPlugin(d.args.plugin).name)}?`),
    body: (d) => {
      const p = getPlugin(d.args.plugin);
      const src = p.origin.startsWith('source:') ? p.origin.slice(7) : '';
      return `<p>${L('已经装了这个应用的虚拟机会保留它，以及它们保存的卸载脚本。之后新的安装不再用这个插件。', 'VMs that have the app keep it, and the uninstall script they keep. New installs no longer use this plugin.')}</p>
        ${p.overridden === 'builtin' ? `<p>${L('内置的应用会重新顶上。', 'The built-in app takes its place again.')}</p>` : ''}
        ${src ? `<p class="hint">${L(`来源 ${esc(src)} 仍然列出它，可以再次下载。`, `The source ${esc(src)} still lists it, to download again.`)}</p>` : ''}
        <div class="cmdline"><code>${esc(`pvm app plugin rm ${p.id}`)}</code></div>`;
    },
    ok: () => L('移除插件', 'Remove plugin'),
    run: (d) => {
      const p = getPlugin(d.args.plugin);
      closeDlg();
      quickTask([`移除插件 ${p.id}`, `Remove app plugin ${p.id}`], { type: 'plugin', id: p.id }, [`pvm app plugin rm ${p.id}`], [['移除', 'Removing', 500, [`removed plugin ${p.id}`]]], () => {
        if (p.overridden === 'builtin') Object.assign(p, { origin: 'builtin', ver: 'builtin', overridden: '', desc: p.desc.map((x) => x.replace(/，来自本机安装的软件包$|, from a package installed on this computer$/, '')) });
        else if (p.origin.startsWith('source:')) p.installed = false;
        else D().plugins = D().plugins.filter((x) => x !== p);
        toast(L(`${p.name} 的插件已移除`, `Removed the plugin of ${p.name}`));
      });
      renderAll();
    },
  }),
  package: {
    init: (d) => { Object.assign(d.form, { from: 'file', path: '', link: '', key: '', unsigned: false, override: false, err: '' }); },
    render: (d) => {
      const f = d.form;
      return { title: L('安装插件软件包', 'Install a plugin package'), icon: 'download',
        body: `<p class="hint">${L('来自本机文件或 https:// 链接的 .pvmapp 软件包。', 'A .pvmapp package from a file on this computer or from an https:// link.')}</p>
          <div class="field"><span class="flabel">${L('来自', 'From')}</span><div class="seg" role="group" aria-label="${L('来自', 'From')}" style="align-self:flex-start">${[['file', '文件', 'File'], ['link', '链接', 'Link']].map(([id, zh, en]) => `<button type="button" aria-pressed="${f.from === id}" data-a="pkg-from" data-id="${id}">${L(zh, en)}</button>`).join('')}</div></div>
          ${f.from === 'file' ? `<div class="field"><span class="flabel">${L('文件', 'File')}</span><div class="row-gap">${btn(L('选择文件…', 'Choose a file…'), 'pkg-file', { cls: 'btn--sm', icon: 'folder', k: 'pkg-file' })}${f.path ? `<code>${esc(f.path)}</code>` : ''}</div><span class="err" id="f-path-e" role="alert"></span></div>`
            : fld('link', L('链接', 'Link'), f.link, { mono: true, ph: 'https://example.com/my-app_1.0.0.pvmapp', auto: true })}
          ${area('key', L('公钥', 'Public key'), f.key, L('可选：给软件包签名的 OpenSSH 公钥。', 'Optional: the OpenSSH public key the package is signed with.'))}
          <label class="check"><input type="checkbox" data-c="dlg" data-key="unsigned" data-k="dlg-unsigned" ${f.unsigned ? 'checked' : ''}><span>${L('允许未签名的软件包', 'Allow an unsigned package')}</span></label>
          ${f.unsigned ? notice('warn', 'warning', L('pvm 无法确认未签名的软件包是谁做的、有没有被改过。只安装来自你信任之处的软件包。', 'pvm cannot tell who made an unsigned package, or whether it was changed. Install one only from a place you trust.')) : ''}
          <label class="check"><input type="checkbox" data-c="dlg" data-key="override" data-k="dlg-override" ${f.override ? 'checked' : ''}><span>${L('替换同一 id 的应用', 'Replace an app with the same id')}<small>${L('同一 id 的内置应用或其他来源的应用，会让位给这个软件包。', 'A built-in app, or one from another origin, gives way to this package.')}</small></span></label>
          ${f.err && !f.override ? notice('danger', 'alert', esc(f.err)) : ''}
          <div class="cmdline"><code id="pkgPrev">${esc(pkgCmd(f))}</code></div>`,
        foot: cancelBtn() + dlgBtn(L('安装', 'Install'), 'dlg-ok', 'btn--primary') };
    },
    onInput: (d) => { d.form.err = ''; const p = $('#pkgPrev'); if (p) p.textContent = pkgCmd(d.form); },
    ok: (d) => {
      const f = d.form;
      const target = pkgTarget(f);
      if (f.from === 'file' && !fieldError('path', target ? '' : L('请选择一个 .pvmapp 文件。', 'Choose a .pvmapp file.'))) { $('#dlg [data-k="pkg-file"]').focus(); return; }
      if (f.from === 'link' && !fieldError('link', /^https:\/\/\S+$/.test(target) ? '' : L('请输入以 https:// 开头的链接。', 'Enter a link that starts with https://.'))) { $('#f-link').focus(); return; }
      if (!fieldError('key', !f.key.trim() || KEY_RE.test(f.key.trim()) ? '' : L('请粘贴一个 OpenSSH 公钥，类型为 ecdsa-sha2-nistp384、ecdsa-sha2-nistp521 或 ssh-ed25519。', 'Paste one OpenSSH public key of type ecdsa-sha2-nistp384, ecdsa-sha2-nistp521 or ssh-ed25519.'))) { $('#f-key').focus(); return; }
      const id = (target.split(/[\\/]/).pop() || '').replace(/[_.].*$/, '').toLowerCase() || 'demo';
      const was = getPlugin(id);
      /* an id the catalog has needs --override; the dialog says so and stays */
      if (was && (was.origin === 'builtin' || (was.installed && was.origin !== 'local')) && !f.override) {
        f.err = L('目录里已经有这个 id 的应用。勾选“替换同一 id 的应用”，即可用这个软件包替换它。', 'The catalog already has an app with this id. Tick Replace an app with the same id to install the package in its place.');
        renderDlg();
        const o = $('#dlg [data-k="dlg-override"]');
        if (o) o.focus();
        return;
      }
      const cmd = pkgCmd(f);
      closeDlg();
      quickTask([`安装插件 ${id}`, `Install app plugin ${id}`], { type: 'plugin', id }, [cmd], [['读取软件包', 'Reading the package', 600, [`read ${id} 2.0.0`]], ['安装', 'Installing', 700, [`installed plugin ${id}`]]], () => {
        const dd = D();
        const np = plugin(id, was ? was.name : id, '2.0.0', 'local', { overridden: was && was.origin !== 'local' && (was.origin === 'builtin' || was.installed) ? was.origin : '', window: was ? was.window : true, desc: was ? was.desc : ['来自本机软件包的应用', 'An app from a local package'], rec: was ? was.rec : {} });
        dd.plugins = [...dd.plugins.filter((p) => p.id !== id), np].sort((a, b) => a.id.localeCompare(b.id));
        toast(L(`插件 ${id} 已安装`, `Installed the plugin ${id}`), { icon: 'plug' });
      });
      renderAll();
    },
  },

  qemuMore: {
    init: (d) => { d.form.tag = '11.0'; },
    render: (d) => {
      const avail = [['11.1', L('推荐，已针对 WHPX 和 AVX 验证', 'Recommended; validated on WHPX with AVX')], ['11.0', L('上一个版本', 'The previous release')], ['10.2', L('老版本，兼容旧快照', 'Older; for old snapshots')], ['10.1', L('老版本', 'Older')]];
      return { title: L('安装其他 QEMU 构建', 'Install another QEMU build'), icon: 'download', size: 'narrow',
        body: `<div class="form-stack" role="radiogroup" aria-label="${L('构建', 'Build')}">${avail.map(([tag, h]) => { const has = buildOk(tag); return `<label class="radio-card" style="${has ? 'opacity:.6' : ''}"><input type="radio" name="qb" value="${tag}" data-c="dlg" data-key="tag" data-k="dlg-tag-${tag}" ${has ? 'disabled' : ''} ${d.form.tag === tag && !has ? 'checked' : ''}><span><b>QEMU ${tag}</b><span class="hint">${h}${has ? L(' · 已安装', ' · installed') : ''}</span></span></label>`; }).join('')}</div>
          <div class="cmdline"><code>pvm qemu install ${esc(d.form.tag)}</code></div>`,
        foot: cancelBtn() + dlgBtn(L(`安装 QEMU ${esc(d.form.tag)}`, `Install QEMU ${esc(d.form.tag)}`), 'dlg-ok', 'btn--primary', buildOk(d.form.tag) ? 'disabled' : '') };
    },
    ok: (d) => { const tag = d.form.tag; closeDlg(); installQemu(tag, false); },
  },
};

/* ===== menus ===== */
function closeMenus(restore) {
  const box = $('#menus');
  if (!S.menu) { box.innerHTML = ''; return; }
  const m = S.menu;
  S.menu = null;
  box.innerHTML = '';
  if (m.anchor && m.anchor.setAttribute) m.anchor.setAttribute('aria-expanded', 'false');
  if (restore) {
    const el = (m.anchor && document.contains(m.anchor) && m.anchor) || findKey(document, m.openerKey);
    if (el) el.focus();
  }
}
function menuHtml(items, level) {
  return items.map((it, i) => {
    if (it.sep) return '<div class="sep" role="separator"></div>';
    if (it.title) return `<div class="mlabel" role="presentation">${esc(it.title)}</div>`;
    return `<button type="button" role="menuitem" tabindex="-1" data-mi="${i}" data-level="${level}" class="${it.danger ? 'danger' : ''}" ${it.disabled ? 'aria-disabled="true"' : ''} ${it.sub ? 'aria-haspopup="menu" aria-expanded="false"' : ''}>${it.icon ? ic(it.icon) : it.app ? appIcon(it.app, 'appicon--xs') : '<span style="width:16px"></span>'}<span>${it.bold ? `<b>${esc(it.label)}</b>` : esc(it.label)}</span>${it.sub ? `<span class="kbd">${ic('chev')}</span>` : it.kbd ? `<span class="kbd">${esc(it.kbd)}</span>` : ''}</button>`;
  }).join('');
}
function placeMenu(el, x, y, alignRight, above) {
  const r = el.getBoundingClientRect();
  let left = alignRight ? x - r.width : x;
  let top = above ? y - r.height : y;
  left = Math.min(Math.max(8, left), window.innerWidth - r.width - 8);
  if (top + r.height > window.innerHeight - 8) top = Math.max(8, y - r.height - (above ? 0 : 4));
  top = Math.max(8, top);
  el.style.left = `${left}px`;
  el.style.top = `${top}px`;
}
function openMenu(anchor, items, o = {}) {
  closeMenus();
  const m = document.createElement('div');
  m.className = 'menu';
  m.setAttribute('role', 'menu');
  if (o.label) m.setAttribute('aria-label', o.label);
  m.innerHTML = menuHtml(items, 0);
  $('#menus').appendChild(m);
  S.menu = { el: m, items, anchor: o.point ? null : anchor, openerKey: focusKey(o.point ? document.activeElement : anchor), sub: null };
  if (o.point) placeMenu(m, o.point.x, o.point.y, false, false);
  else {
    const r = anchor.getBoundingClientRect();
    if (o.above) placeMenu(m, r.right, r.top - 6, true, true);
    else placeMenu(m, r.right, r.bottom + 4, true, false);
    anchor.setAttribute('aria-expanded', 'true');
  }
  const first = m.querySelector('[role=menuitem]:not([aria-disabled=true])');
  if (first) first.focus();
}
function openSub(btnEl) {
  const lvl = Number(btnEl.dataset.level);
  if (lvl !== 0) return;
  const it = S.menu.items[Number(btnEl.dataset.mi)];
  closeSub();
  const m = document.createElement('div');
  m.className = 'menu';
  m.setAttribute('role', 'menu');
  m.innerHTML = menuHtml(it.sub, 1);
  $('#menus').appendChild(m);
  const r = btnEl.getBoundingClientRect();
  const w = m.getBoundingClientRect().width;
  const right = r.right + w + 4 < window.innerWidth;
  placeMenu(m, right ? r.right + 2 : r.left - 2, r.top - 4, !right, false);
  S.menu.sub = { el: m, items: it.sub, parent: btnEl };
  btnEl.setAttribute('aria-expanded', 'true');
  return m;
}
function closeSub() {
  if (S.menu && S.menu.sub) {
    S.menu.sub.parent.setAttribute('aria-expanded', 'false');
    S.menu.sub.el.remove();
    S.menu.sub = null;
  }
}
function menuActivate(btnEl) {
  if (!S.menu || btnEl.getAttribute('aria-disabled') === 'true') return;
  const lvl = Number(btnEl.dataset.level);
  const items = lvl === 0 ? S.menu.items : S.menu.sub.items;
  const it = items[Number(btnEl.dataset.mi)];
  if (it.sub) { const sm = openSub(btnEl); const f = sm && sm.querySelector('[role=menuitem]:not([aria-disabled=true])'); if (f) f.focus(); return; }
  const keep = S.menu.openerKey;
  closeMenus(!it.noRestore);
  if (it.run) it.run();
  if (!S.dlg && keep && !it.noRestore) { const el = findKey(document, keep); if (el && document.activeElement === document.body) el.focus(); }
}
function appMenuItems(appId, src) {
  const vmn = appVm(appId);
  const name = appName(appId);
  const fav = isFav(appId);
  return [
    { label: L(`打开 ${name}`, `Open ${name}`), icon: 'play', bold: true, run: () => doLaunch(appId, src) },
    { label: L('在新窗口打开', 'Open in a new window'), icon: 'window', run: () => doLaunch(appId, src, { newWin: true }) },
    { sep: true },
    { label: fav ? L('从收藏移除', 'Unpin from favorites') : L('固定到收藏', 'Pin to favorites'), icon: 'star', run: () => toggleFav(appId) },
    { label: L('添加桌面快捷方式…', 'Add a desktop shortcut…'), icon: 'monitor', run: () => openDlg('shortcut', { appId, where: 'desk' }) },
    { label: L('添加到开始菜单…', 'Add to the Start menu…'), icon: 'start', run: () => openDlg('shortcut', { appId, where: 'start' }) },
    { sep: true },
    { label: L(`${vmn} 的应用设置…`, `App settings for ${vmn}…`), icon: 'sliders', run: () => openDlg('appSettings', { vm: vmn }) },
    { label: L(`在终端打开 ${vmn}`, `Open ${vmn} in a terminal`), icon: 'terminal', run: () => vmTerm(vmn) },
    { sep: true },
    { label: L(`从 ${vmn} 卸载…`, `Uninstall from ${vmn}…`), icon: 'trash', danger: true, run: () => openDlg('uninstall', { appId }) },
  ];
}
function vmMenuItems(vmn) {
  const v = getVm(vmn);
  return [
    { label: L('打开详情', 'Open details'), icon: 'info', run: () => openVm(vmn, 'overview') },
    { label: L('用命令打开程序…', 'Open a program by command…'), icon: 'terminal', run: () => openDlg('runCmd', { vm: vmn }) },
    { sep: true },
    { label: L('应用设置…', 'App settings…'), icon: 'sliders', run: () => openDlg('appSettings', { vm: vmn }) },
    { label: L('安装程序…', 'Install programs…'), icon: 'download', run: () => openDlg('install', { vm: vmn }) },
    { label: L('调整资源…', 'Resize…'), icon: 'cpu', run: () => openDlg('resize', { vm: vmn }) },
    { label: L('更换出口…', 'Change exit…'), icon: 'globe', run: () => openDlg('route', { vm: vmn }) },
    { label: L('快照…', 'Snapshots…'), icon: 'camera', run: () => openVm(vmn, 'snaps') },
    { label: L('高级：QEMU 构建和 AVX…', 'Advanced: QEMU build and AVX…'), icon: 'bolt', run: () => openVm(vmn, 'adv') },
    { sep: true },
    { label: L(`删除 ${vmn}…`, `Delete ${vmn}…`), icon: 'trash', danger: true, disabled: v.state === 'starting', run: () => openDlg('rmVm', { vm: vmn }) },
  ];
}
function exitMenuItems(name) {
  const e = getExit(name);
  const it = [{ label: L('测试', 'Test'), icon: 'pulse', run: () => exitTest(name) }];
  if (e.kind === 'pvm') it.push({ label: L('导出 WireGuard 配置…', 'Export a WireGuard config…'), icon: 'qr', run: () => openDlg('wg', { exit: name }) }, { label: L('生成邀请…', 'Create an invite…'), icon: 'link', run: () => openDlg('invite', { exit: name }) });
  if (e.kind === 'mihomo') it.push({ label: L('编辑链路…', 'Edit chain…'), icon: 'edit', run: () => openDlg('chain', { exit: name }) });
  it.push({ sep: true }, { label: L(`删除 ${name}…`, `Delete ${name}…`), icon: 'trash', danger: true, run: () => openDlg('rmExit', { exit: name }) });
  return it;
}
function groupMenuItems(name) {
  return [
    { label: L('编辑成员…', 'Edit members…'), icon: 'edit', run: () => openDlg('group', { group: name }) },
    { sep: true },
    { label: L(`删除 ${name}…`, `Delete ${name}…`), icon: 'trash', danger: true, run: () => openDlg('rmGroup', { group: name }) },
  ];
}
function ruleGroupMenuItems(name) {
  return [{ label: L(`删除 ${name}…`, `Delete ${name}…`), icon: 'trash', danger: true, run: () => openDlg('rmRuleGroup', { group: name }) }];
}
function trayItems() {
  const d = D();
  const ids = appIds();
  const favs = d.favs.filter((id) => ids.includes(id));
  const recent = d.recent.filter((id) => ids.includes(id) && !favs.includes(id)).slice(0, 4);
  const appItem = (id) => ({ label: `${appName(id)} (${appVm(id)})`, app: id.split('/')[1], run: () => launch(id, 'tray') });
  const sub = [];
  if (favs.length) sub.push({ title: L('收藏', 'Favorites') }, ...favs.map(appItem));
  if (recent.length) sub.push({ sep: true }, { title: L('最近使用', 'Recently used') }, ...recent.map(appItem));
  if (!sub.length) sub.push({ label: L('还没有应用', 'No apps yet'), disabled: true });
  sub.push({ sep: true }, { label: L('所有应用…', 'All apps…'), icon: 'grid', run: () => { showWin(); S.ui.launcher = true; renderLauncher(); renderTitlebar(); const q = $('#launchQ'); if (q) q.focus(); }, noRestore: true });
  const n = runningTasks().length;
  return [
    { title: 'PVM Desktop' },
    { label: L('打开 PVM Desktop', 'Open PVM Desktop'), icon: 'window', bold: true, run: () => { showWin(); $('#main').focus(); }, noRestore: true },
    { label: L('应用', 'Apps'), icon: 'grid', sub },
    { label: n ? L(`任务（${n} 个在运行）`, `Tasks (${n} running)`) : L('任务', 'Tasks'), icon: 'list', run: () => { showWin(); S.ui.drawer = true; renderChrome(); }, noRestore: true },
    { sep: true },
    { label: L('退出 PVM Desktop', 'Quit PVM Desktop'), icon: 'power', run: () => { hideWin(); deskNote(L('原型里不会真的退出。真实的 PVM 退出后，虚拟机和出口由守护进程继续运行。', 'The prototype doesn’t really quit. In real PVM, the daemon keeps the VMs and exits running after you quit.')); } },
  ];
}
function deskMenuItems(id) {
  if (id === 'pvm') return [{ label: L('打开', 'Open'), icon: 'window', bold: true, run: () => openDesk('pvm') }];
  /* a folder's menu has "Create PVM workspace" while Settings has it on */
  if (id === 'folder') {
    return [{ label: L('打开', 'Open'), icon: 'folder', bold: true, run: () => openDesk('folder') },
      ...(D().settings.explorer ? [{ sep: true }, { label: L('创建 PVM 工作区', 'Create PVM workspace'), icon: 'plusCircle', run: () => wsFromExplorer(DESK_FOLDER) }] : [])];
  }
  const sc = D().shortcuts.find((s) => s.id === id);
  return [
    { label: L('打开', 'Open'), icon: 'play', bold: true, run: () => openDesk(id) },
    { label: L('属性：目标', 'Properties: target'), icon: 'info', run: () => deskNote(`pvm-desktop.exe --launch ${sc.app}`) },
    { sep: true },
    { label: L('删除快捷方式', 'Delete shortcut'), icon: 'trash', danger: true, run: () => { sc.desk = false; if (!sc.start) D().shortcuts = D().shortcuts.filter((s) => s !== sc); renderDesk(); } },
  ];
}
