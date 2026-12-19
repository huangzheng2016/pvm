'use strict';
/* ===== Steps a command reports, as pvm does with --json: a tree with each step's
   state, what it measured and the time pvm expects it to take. A task that runs
   such commands has t.trees, one per command (null for a command that reports
   none), and each of its phases names the command (c) and the step (path) it
   plays. Every time shown is one pvm would send; the prototype plays the steps
   SPEED times faster than they take, so those times run faster than the clock. ===== */
const SPEED = 20;
const MiB = 1024 * 1024;
const msFor = (seconds) => Math.round((seconds * 1000) / SPEED);

function stepNode(id, label, usual = null, kids = []) {
  return { id, label, usual, kids, state: 'pending', detail: '', unit: '', done: 0, total: 0, rate: 0, elapsed: 0, began: 0 };
}
function nodeAt(t, c, path) {
  let list = (t.trees && t.trees[c]) || [];
  let n = null;
  for (const id of path.split('/')) {
    n = list.find((x) => x.id === id);
    if (!n) return null;
    list = n.kids;
  }
  return n;
}
const phaseNode = (t, st) => (st.path ? nodeAt(t, st.c || 0, st.path) : null);

/* ===== words and numbers ===== */
function sizeScale(n) {
  if (n >= 1024 * MiB) return { per: 1024 * MiB, unit: 'GiB', places: 2 };
  if (n >= MiB) return { per: MiB, unit: 'MiB', places: n >= 100 * MiB ? 0 : 1 };
  return n >= 1024 ? { per: 1024, unit: 'KiB', places: 0 } : { per: 1, unit: 'B', places: 0 };
}
const sizeText = (n) => { const s = sizeScale(n); return `${(n / s.per).toFixed(s.places)} ${s.unit}`; };
/* both numbers in the unit of the total: 245 / 620 MiB */
const sizePair = (done, total) => { const s = sizeScale(total); return `${(done / s.per).toFixed(s.places)} / ${(total / s.per).toFixed(s.places)} ${s.unit}`; };
const pad2 = (n) => String(n).padStart(2, '0');
function duration(sec) {
  const s = Math.max(0, Math.round(sec));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const x = s % 60;
  if (LANG === 'zh') {
    if (h > 0) return `${h} 小时${m > 0 ? ` ${m} 分` : ''}`;
    return m > 0 ? `${m}${x > 0 ? ` 分 ${x} 秒` : ' 分钟'}` : `${x} 秒`;
  }
  return s < 60 ? `${s}s` : s < 3600 ? `${m}m ${pad2(x)}s` : `${h}h ${pad2(m)}m`;
}
const tookText = (s) => (s < 1 ? L(`${s.toFixed(1)} 秒`, `${s.toFixed(1)}s`) : duration(Math.floor(s)));
/* null is unknown and 0 is overdue: neither is a time to show */
const leftText = (eta) => (eta !== null && eta > 0 ? L(`约剩余 ${duration(eta)}`, `~${duration(eta)} left`) : '');
const unknownText = () => L('剩余时间未知', 'Time left unknown');
const mmss = (s) => `${pad2(Math.floor(s / 60))}:${pad2(Math.floor(s % 60))}`;
const STEP_WORDS = { pending: ['等待中', 'Pending'], running: ['运行中', 'Running'], done: ['完成', 'Done'], failed: ['失败', 'Failed'], skipped: ['已跳过', 'Skipped'] };
const stepWord = (s) => P(STEP_WORDS[s]);
const setText = (el, text) => { if (el && el.textContent !== text) el.textContent = text; };

/* ===== playing a phase: the ticker in core.js calls these ===== */
function stepBegin(t, st, now) {
  const c = st.c || 0;
  if (!t.cmdTimes[c]) t.cmdTimes[c] = { began: now, ended: 0 };
  (st.pre || []).forEach((s) => t.out.push({ k: '', s, c }));
  if (st.begin) st.begin(t);
  const n = phaseNode(t, st);
  if (!n) return;
  if (st.skip !== undefined) { n.state = 'skipped'; n.detail = st.skip; return; }
  n.state = 'running';
  n.began = now;
  if (st.detail) n.detail = st.detail;
}
function stepTick(t, st, frac, now) {
  const n = phaseNode(t, st);
  if (!n || n.state !== 'running') return;
  n.elapsed = ((now - n.began) * SPEED) / 1000;
  const m = st.m;
  if (m && m.kind === 'bytes') {
    const size = m.total || m.size;
    Object.assign(n, { unit: 'bytes', total: m.total || 0, done: Math.round(size * frac) });
    /* a measured rate wavers a little; there is none in the first moments */
    const waver = 0.84 + (0.32 * ((Math.floor(now / 450) * 7) % 11)) / 10;
    n.rate = frac < (m.wait ?? 0.1) ? 0 : (size / ((st.ms * SPEED) / 1000)) * waver;
  } else if (m && m.kind === 'packages') {
    Object.assign(n, { unit: 'packages', total: m.total, done: Math.floor((m.upTo ?? m.total) * frac) });
  } else if (m && m.kind === 'percent') {
    Object.assign(n, { unit: 'percent', total: 100, done: Math.min(99, Math.floor(frac * 100)) });
  }
  if (m && m.detail) n.detail = m.detail(frac);
  (st.details || []).forEach(([at, text]) => { if (frac >= at) n.detail = text; });
}
function lastPhaseOf(t, c) {
  for (let i = t.steps.length - 1; i >= 0; i -= 1) if ((t.steps[i].c || 0) === c) return i;
  return -1;
}
function stepEnd(t, st, now) {
  const n = phaseNode(t, st);
  if (n && n.state === 'running') {
    n.state = 'done';
    n.elapsed = ((now - n.began) * SPEED) / 1000;
    n.rate = 0;
    if (n.unit === 'percent' || n.unit === 'packages') n.done = n.total;
    if (n.unit === 'bytes') n.done = st.m.total || st.m.size;
    if (st.doneDetail !== undefined) n.detail = st.doneDetail;
  }
  const c = st.c || 0;
  if (t.steps.indexOf(st) === lastPhaseOf(t, c) && t.cmdTimes[c]) t.cmdTimes[c].ended = now;
  if (st.end) st.end(t);
}
/* stepFail ends the task in the step a phase plays; nothing after it runs */
function stepFail(t, st, now) {
  const c = st.c || 0;
  const n = phaseNode(t, st);
  if (n) {
    n.state = 'failed';
    n.elapsed = ((now - n.began) * SPEED) / 1000;
    n.rate = 0;
    if (st.fail.detail) n.detail = st.fail.detail;
  }
  if (t.cmdTimes[c]) t.cmdTimes[c].ended = now;
  Object.assign(t, { failCmd: c, failPath: st.path || '', error: st.fail.error, remaining: t.cmds.slice(c + 1), ended: now });
  if (st.fail.apply) st.fail.apply(t);
  t.vmCreated = t.kind === 'create' && !!getVm(t.obj.id);
}
/* stopRemaining ends a task asked to stop after the command at work */
function stopRemaining(t, st, now) {
  const c = st.c || 0;
  Object.assign(t, { state: 'fail', failCmd: -1, failPath: '', error: 'stopped before this step; the steps from here on did not run', remaining: t.cmds.slice(c), ended: now });
  t.err = [t.error, t.error];
  t.vmCreated = t.kind === 'create' && !!getVm(t.obj.id);
  if (t.onFail) t.onFail(t);
  emit(t, 'fail');
  renderAll();
}

/* ===== what the tree says: states, times and how far it is ===== */
function cmdRange(t, c) {
  let first = -1;
  let last = -1;
  t.steps.forEach((st, i) => { if ((st.c || 0) === c) { if (first < 0) first = i; last = i; } });
  return [first, last];
}
function cmdState(t, c) {
  const [first, last] = cmdRange(t, c);
  if (t.state === 'fail' && t.failCmd === c) return 'failed';
  if (t.state === 'done' || t.i > last) return 'done';
  if (t.state === 'run' && t.i >= first) return 'running';
  return 'pending';
}
const runningCmd = (t) => (t.state === 'run' && t.steps[t.i] ? t.steps[t.i].c || 0 : -1);
function sumOf(list) {
  const left = list.filter((d) => d.remains);
  return { eta: left.length && left.every((d) => d.eta !== null) ? left.reduce((a, d) => a + d.eta, 0) : null, elapsed: list.reduce((a, d) => a + d.elapsed, 0), remains: left.length > 0 };
}
/* derive is a step as it shows: a step with steps of its own takes its state and
   times from them. A step still at work when its command ended shows as it ended. */
function derive(n, ended) {
  if (!n.kids.length) {
    const state = n.state === 'running' && ended ? ended : n.state;
    let eta = null;
    if (state === 'running') {
      if (n.unit === 'bytes' && n.total > 0) eta = n.rate > 0 ? Math.ceil(Math.max(0, n.total - n.done) / n.rate) : null;
      else if (n.usual !== null) eta = Math.max(0, Math.ceil(n.usual - n.elapsed));
    } else if (state === 'pending') eta = n.usual;
    return { n, state, eta, elapsed: n.elapsed, remains: state === 'running' || state === 'pending', kids: [] };
  }
  const kids = n.kids.map((k) => derive(k, ended));
  const s = kids.map((k) => k.state);
  const state = n.state === 'skipped' ? 'skipped'
    : s.includes('failed') ? 'failed'
      : s.every((x) => x === 'skipped') ? 'skipped'
        : s.every((x) => x === 'done' || x === 'skipped') ? 'done'
          : s.every((x) => x === 'pending') ? 'pending' : 'running';
  return { n, state, ...sumOf(kids), kids };
}
function cmdView(t, c) {
  const state = cmdState(t, c);
  const ended = state === 'done' || state === 'failed' ? state : '';
  const list = (t.trees[c] || []).map((n) => derive(n, ended));
  return { state, ended, list, ...sumOf(list), failPath: t.state === 'fail' && t.failCmd === c ? t.failPath : '', error: t.error || '' };
}
function partOf(d) {
  const n = d.n;
  return d.state === 'running' && n.total > 0 && ['bytes', 'packages', 'percent'].includes(n.unit) ? Math.min(1, n.done / n.total) : 0;
}
/* reachedOf counts steps, not time: every step without steps of its own counts
   the same, and the one at work by what it measured */
function reachedOf(list) {
  let all = 0;
  let got = 0;
  const walk = (ds, over) => ds.forEach((d) => {
    const ended = over || d.state === 'done' || d.state === 'skipped';
    if (d.kids.length) { walk(d.kids, ended); return; }
    all += 1;
    got += ended ? 1 : partOf(d);
  });
  walk(list, false);
  return all ? got / all : 0;
}
/* the task's bar counts commands; one that reports none counts half while it runs */
function stepPct(t) {
  let got = 0;
  t.cmds.forEach((_, c) => {
    const v = cmdView(t, c);
    if (v.state === 'done') got += 1;
    else if (v.state === 'running') got += t.trees[c] ? reachedOf(v.list) : 0.5;
  });
  return got / t.cmds.length;
}
/* the time left of the command at work; unknown only for one that reports steps */
function taskEtaText(t) {
  const c = runningCmd(t);
  if (c < 0 || !t.trees[c]) return '';
  const v = cmdView(t, c);
  return leftText(v.eta) || (v.eta === null ? unknownText() : '');
}
function cmdStateText(t, c) {
  const v = cmdView(t, c);
  const times = t.cmdTimes[c];
  const time = v.state === 'running' ? (t.trees[c] ? leftText(v.eta) : '')
    : v.state === 'done' && times && times.ended ? tookText(((times.ended - times.began) * SPEED) / 1000) : '';
  return stepWord(v.state) + (time ? ` · ${time}` : '');
}
function atWorkLeaf(list) {
  for (const d of list) if (d.state === 'running') return (d.kids.length && atWorkLeaf(d.kids)) || d;
  return null;
}
/* the step at work by the name pvm gives it, else by its command */
function steppedStatus(t) {
  if (t.state === 'run') {
    const c = Math.max(0, runningCmd(t));
    const leaf = t.trees[c] ? atWorkLeaf(cmdView(t, c).list) : null;
    return `${L(`第 ${c + 1}/${t.cmds.length} 步`, `Step ${c + 1} of ${t.cmds.length}`)} · <span lang="en">${esc(leaf ? leaf.n.label : t.cmds[c])}</span>`;
  }
  if (t.state === 'done') return L('完成', 'Done');
  if (t.state === 'fail' && t.cancelled) return L('已取消创建', 'Creation cancelled');
  if (t.state === 'fail') return `${L('失败：', 'Failed: ')}<span lang="en">${esc(t.error.split('\n')[0])}</span>`;
  return L('已取消', 'Cancelled');
}
const simElapsed = (t) => (((t.ended || performance.now()) - t.began) * SPEED) / 1000;

/* ===== drawing the tree ===== */
function measureOf(d) {
  const n = d.n;
  if (n.unit === 'bytes') {
    const rate = d.state === 'running' && n.rate > 0 ? `${sizeText(n.rate)}/s` : '';
    if (n.total > 0) return { text: sizePair(n.done, n.total), part: Math.min(1, n.done / n.total), rate };
    /* bytes without a total: what has arrived, and a bar that only says it is at work */
    return n.done > 0 ? { text: sizeText(n.done), part: null, rate } : null;
  }
  if (n.total <= 0) return null;
  if (n.unit === 'packages') return { text: L(`${n.done} / ${n.total} 个软件包`, `${n.done} / ${n.total} packages`), part: n.done / n.total, rate: '' };
  if (n.unit === 'percent') return { text: `${Math.round((n.done / n.total) * 100)}%`, part: n.done / n.total, rate: '' };
  return null;
}
/* what stands at the end of a step's line: the time left while it runs, the time
   it took, the time pvm expects of one that has not started, or how it ended */
function endingOf(d, ended) {
  if (d.state === 'running') return leftText(d.eta) || (d.eta === null && !d.kids.length ? unknownText() : '');
  if (d.state === 'done') return d.elapsed > 0 ? tookText(d.elapsed) : '';
  if (d.state === 'pending') return !ended && d.eta !== null && d.eta > 0 ? L(`约 ${duration(d.eta)}`, `~${duration(d.eta)}`) : '';
  return stepWord(d.state);
}
function subSign(state) {
  if (state === 'running') return '<span class="spinner"></span>';
  if (state === 'done') return ic('check');
  if (state === 'skipped') return ic('minus');
  if (state === 'failed') return ic('cross');
  return '';
}
function rowFields(d, path, view) {
  const m = d.state === 'running' || d.state === 'failed' ? measureOf(d) : null;
  /* pvm gives a failed step the error as its detail: the notice shows it once */
  const detail = d.state === 'failed' && view.error && d.n.detail && view.error.includes(d.n.detail) ? '' : d.n.detail;
  return { m, detail, meta: endingOf(d, view.ended), word: d.state === 'skipped' || d.state === 'failed' ? '' : stepWord(d.state), failed: view.failPath === path };
}
function subRows(list, prefix, view) {
  return list.map((d) => {
    const path = prefix + d.n.id;
    const f = rowFields(d, path, view);
    const width = f.m && f.m.part !== null ? (f.m.part * 100).toFixed(1) : 0;
    return `<li class="sub" data-path="${esc(path)}" data-state="${d.state}"${f.failed ? ' data-failed=""' : ''}>
      <span class="sub-mark" aria-hidden="true">${subSign(d.state)}</span>
      <div class="sub-line"><span class="sub-name" lang="en">${esc(d.n.label)}</span><span class="sr-only sub-word">${esc(f.word)}</span><span class="sub-meta">${esc(f.meta)}</span></div>
      <div class="sub-figures"${f.m ? '' : ' hidden'}><div class="sub-bar"${f.m && f.m.part === null ? ' data-unknown=""' : ''} aria-hidden="true"><i style="width:${width}%"></i></div><div class="sub-counts"><span class="sub-amount">${f.m ? esc(f.m.text) : ''}</span><span class="sub-rate">${f.m ? esc(f.m.rate) : ''}</span></div></div>
      <p class="sub-detail" lang="en"${f.detail ? '' : ' hidden'}>${esc(f.detail)}</p>
      ${d.kids.length ? `<ol class="subs">${subRows(d.kids, `${path}/`, view)}</ol>` : ''}
    </li>`;
  }).join('');
}
/* pvm reports a command's steps once it runs: one that has not run shows none */
function treeHtml(t, c) {
  if (!t.trees[c] || cmdState(t, c) === 'pending') return '';
  const view = cmdView(t, c);
  return `<ol class="subs" data-tree="${t.id}:${c}" aria-label="${esc(L(`${t.cmds[c]} 的步骤`, `Steps of ${t.cmds[c]}`))}">${subRows(view.list, '', view)}</ol>`;
}
/* patchTree brings a drawn tree up to date in place, so a spinner or a bar is
   not started again by every report */
function patchTree(box, t, c) {
  const view = cmdView(t, c);
  const rows = new Map($$('li.sub', box).map((li) => [li.dataset.path, li]));
  const walk = (list, prefix) => list.forEach((d) => {
    const path = prefix + d.n.id;
    const li = rows.get(path);
    if (li) {
      const f = rowFields(d, path, view);
      if (li.dataset.state !== d.state) { li.dataset.state = d.state; li.querySelector('.sub-mark').innerHTML = subSign(d.state); }
      li.toggleAttribute('data-failed', f.failed);
      setText(li.querySelector('.sub-word'), f.word);
      setText(li.querySelector('.sub-meta'), f.meta);
      const fig = li.querySelector('.sub-figures');
      fig.hidden = !f.m;
      if (f.m) {
        const bar = fig.querySelector('.sub-bar');
        bar.toggleAttribute('data-unknown', f.m.part === null);
        bar.firstElementChild.style.width = `${f.m.part === null ? 0 : (f.m.part * 100).toFixed(1)}%`;
        setText(fig.querySelector('.sub-amount'), f.m.text);
        setText(fig.querySelector('.sub-rate'), f.m.rate);
      }
      const det = li.querySelector('.sub-detail');
      setText(det, f.detail);
      det.hidden = !f.detail;
    }
    if (d.kids.length) walk(d.kids, `${path}/`);
  });
  walk(view.list, '');
}
/* paintSteps runs at every tick of a running task */
function paintSteps(t) {
  $$(`[data-tree^="${t.id}:"]`).forEach((box) => patchTree(box, t, Number(box.dataset.tree.split(':')[1])));
  $$(`[data-cs^="${t.id}:"]`).forEach((el) => setText(el, cmdStateText(t, Number(el.dataset.cs.split(':')[1]))));
  const eta = taskEtaText(t);
  $$(`[data-te="${t.id}"]`).forEach((el) => { setText(el, eta); el.hidden = !eta; });
  $$(`[data-clock="${t.id}"]`).forEach((el) => setText(el, mmss(simElapsed(t))));
}

/* ===== the commands of a task, in the task drawer ===== */
function cmdSign(state) {
  if (state === 'running') return '<span class="spinner"></span>';
  if (state === 'done') return ic('check');
  if (state === 'failed') return ic('cross');
  return '';
}
const cmdOut = (t, c) => t.out.filter((o) => (o.c || 0) === c);
/* the command at work shows its output unless it reports steps, and a failed one
   does too; a click on the toggle decides from then on */
function outShown(t, c, state) {
  const k = `${t.id}:${c}`;
  if (k in S.ui.outOpen) return S.ui.outOpen[k];
  return state === 'failed' || (state === 'running' && !t.trees[c]);
}
function drawerCmds(t) {
  return t.cmds.map((cmd, c) => {
    const state = cmdState(t, c);
    const lines = cmdOut(t, c);
    const shown = lines.length > 0 && outShown(t, c, state);
    const n = lines.length;
    return `<li class="cstep" data-state="${state}"><span class="cstep-mark" aria-hidden="true">${cmdSign(state)}</span><div class="cstep-body">
      <div class="cstep-line"><code class="cstep-cmd">${esc(cmd)}</code><span class="cstep-state" data-cs="${t.id}:${c}">${esc(cmdStateText(t, c))}</span><button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="copy" data-id="${esc(cmd)}" aria-label="${L('复制命令', 'Copy the command')}" title="${L('复制命令', 'Copy the command')}">${ic('copy')}</button></div>
      ${treeHtml(t, c)}
      ${n ? `<button type="button" class="step-toggle" data-a="out-toggle" data-id="${t.id}:${c}" aria-expanded="${shown}">${shown ? L('收起输出', 'Hide output') : L(`查看输出（${n} 行）`, `Show output, ${n} line${n > 1 ? 's' : ''}`)}</button>` : ''}
      ${shown ? `<pre class="term" tabindex="0" lang="en" aria-label="${esc(L(`${cmd} 的输出`, `Output of ${cmd}`))}">${lines.map((o) => `<span class="${o.k || ''}">${esc(o.s)}</span>`).join('\n')}</pre>` : ''}
    </div></li>`;
  }).join('');
}
function failNotice(t) {
  if (t.cancelled) return notice('info', 'info', L('这次创建已取消，pvm 不再保留它的进度。', 'The creation was cancelled; pvm no longer keeps how far it got.'));
  const n = t.failPath ? nodeAt(t, t.failCmd, t.failPath) : null;
  return `<div class="notice notice--danger" role="alert">${ic('alert')}<div class="notice-body">${n ? `<p>${L('失败的步骤：', 'Failed in step ')}<b lang="en">${esc(n.label)}</b></p>` : ''}<p class="err-msg" lang="en">${esc(t.error)}</p></div></div>`;
}
/* createOffer is what a failed create can still do: go on from where it failed
   while the daemon keeps it, else by whether the VM exists, run again while its
   request is kept, or open the VM it left */
function createOffer(t) {
  if (t.kind !== 'create' || t.state !== 'fail' || !t.req) return {};
  const name = t.req.name;
  const j = getJob(name);
  if (j && j.status !== 'running') return { resume: true, open: !!getVm(name) };
  if (!t.vmCreated) return S.creates[name] === t.id ? { retry: true, resumes: t.failPath.startsWith('bake/') } : {};
  return getVm(name) ? { open: true } : {};
}
function offerHtml(t, o) {
  const name = t.obj.id;
  const nm = `<b lang="en">${esc(name)}</b>`;
  if (o.resume) return `<p class="hint">${L(`pvm 保留了创建 ${nm} 的进度。继续创建会从失败的那一步接着做。`, `pvm kept how far creating ${nm} got. Resume goes on from the step that failed.`)}</p>`;
  if (o.retry) {
    return `<p class="hint">${L(`${nm} 没有创建出来，可以按同样的设置重试。`, `${nm} was not created, so the same create can run again.`)}${o.resumes ? L('重试会复用保留下来的构建虚拟机，不会从头开始。', ' The retry reuses the build VM that was kept, so it does not start from scratch.') : ''}</p>`;
  }
  if (o.open) return `<p class="hint">${L(`${nm} 已经创建，不能再执行创建。可以到它的页面重新启动，或删除后重新创建。`, `${nm} already exists, so the create cannot run again. Open it to start it, or to delete it and create it again.`)}</p>`;
  if (t.kind === 'create' && !t.vmCreated) return `<p class="hint">${L(`没有撤销任何操作：如果 ${nm} 已经创建，它会出现在虚拟机列表里。`, `Nothing was undone: if ${nm} was created, it is in the VM list.`)}</p>`;
  return '';
}
/* steps a retry runs, or steps of a VM that was never made, are not for the user to run */
function remainingHtml(t, o) {
  if (!t.remaining.length) return '';
  const lead = o.resume ? L('继续创建会运行以下步骤：', 'Resume runs these steps:') : o.retry ? L('重试会重新创建，再运行以下步骤：', 'The retry creates it again, then runs these steps:')
    : t.kind === 'create' && !t.vmCreated ? L('以下步骤没有执行：', 'These steps were not run:')
      : L('以下步骤没有执行。解决问题后，请手动运行：', 'These steps were not run. Fix the problem, then run them by hand:');
  return `<p class="hint">${lead}</p><div class="cmdlines">${t.remaining.map((c) => `<code>${esc(c)}</code>`).join('')}</div>`;
}
function steppedTaskNode(t) {
  const open = S.ui.openTask === t.id;
  const run = t.state === 'run';
  const eta = run ? taskEtaText(t) : '';
  const o = createOffer(t);
  const name = t.obj ? t.obj.id : '';
  const acts = [
    o.resume && btn(L('继续创建', 'Resume'), 'create-resume', { id: t.id, cls: 'btn--sm btn--primary', icon: 'play', aria: L(`继续创建 ${name}`, `Resume creating ${name}`) }),
    o.retry && btn(L('重试', 'Retry'), 'create-retry', { id: t.id, cls: 'btn--sm btn--primary', icon: 'refresh', aria: L(`重试创建 ${name}`, `Retry creating ${name}`) }),
    o.open && btn(L(`查看 ${esc(name)}`, `Open ${esc(name)}`), 'vm-open', { vm: name, cls: `btn--sm ${o.resume ? '' : 'btn--primary'}`, icon: 'server' }),
  ].filter(Boolean).join('');
  /* a create runs in the daemon and is cancelled as a whole, at any step */
  const creates = t.kind === 'create';
  const stoppable = run && (creates || (t.stopAfter === null && runningCmd(t) < t.cmds.length - 1));
  const stopRow = creates ? `${btn(L('取消创建', 'Cancel creation'), 'create-cancel', { id: t.id, cls: 'btn--sm', aria: L(`取消创建 ${name}`, `Cancel creating ${name}`) })}<span class="hint">${L('停止这次创建；已经建出的虚拟机是否保留由你决定。', 'Stops the creation; you choose whether a VM made by then stays.')}</span>`
    : `${btn(L('取消剩下的步骤', 'Cancel the remaining steps'), 'task-stop', { id: t.id, cls: 'btn--sm' })}<span class="hint">${L('正在运行的命令会跑完，之后的步骤不再运行。', 'The command that runs now finishes; the steps after it do not run.')}</span>`;
  return `<div class="task" id="task-${t.id}">
    <button type="button" class="task-head" data-a="task-toggle" data-id="${t.id}" aria-expanded="${open}">
      ${taskIcon(t)}
      <span class="grow"><span class="t">${esc(P(t.title))} ${objChip(t)}</span><span class="s ${t.state === 'fail' ? 'err' : ''}">${steppedStatus(t)}</span></span>
      <span class="when">${esc(P(t.ago))}</span>
    </button>
    ${run ? `<div class="task-progress">${progressBar(t)}<span class="task-eta" data-te="${t.id}"${eta ? '' : ' hidden'}>${esc(eta)}</span></div>` : ''}
    ${open ? `<div class="task-detail">
      <ol class="csteps">${drawerCmds(t)}</ol>
      ${t.state === 'fail' ? `<div class="task-result">${failNotice(t)}${offerHtml(t, o)}${acts ? `<div class="row-gap">${acts}</div>` : ''}${remainingHtml(t, o)}</div>` : ''}
      ${stoppable ? `<div class="task-stop">${stopRow}</div>` : ''}
      ${run && t.stopAfter !== null ? `<p class="hint">${L('正在停止：这条命令跑完后，之后的步骤不再运行。', 'Stopping: once this command ends, the steps after it do not run.')}</p>` : ''}
    </div>` : ''}
  </div>`;
}

/* ===== what pvm reports for each command ===== */
const startTree = () => [stepNode('gateway', 'Gateway and route', 3), stepNode('boot', 'Boot and cloud-init', 34), stepNode('agent', 'Guest agent', 9), stepNode('ready', 'Ready', 1)];
/* startPhases are the stages of `pvm start`, and what each took on this host before */
function startPhases(name, c, o = {}) {
  const fail = o.fail || null;
  return [
    { c, path: 'gateway', label: ['准备网关和路由', 'Preparing the gateway and route'], ms: msFor(3), pre: [`starting ${name} (QEMU ${o.tag || '—'}, ${D().accel})`],
      begin: () => { const v = getVm(name); if (v) { v.state = 'starting'; v.err = null; } } },
    { c, path: 'boot', label: ['等待系统启动', 'Waiting for the system to boot'], ms: msFor(fail ? fail.at : 34), out: ['guest kernel up', 'waiting for SSH ... ok'], fail,
      details: fail && fail.details ? fail.details : [[0, 'qemu pid up (1.4s)'], [0.35, 'waiting for ssh (cloud-init running)'], [0.75, 'SSH and cloud-init ready']] },
    { c, path: 'agent', label: ['等待 agent', 'Waiting for the agent'], ms: msFor(9), detail: 'installing the guest agent', out: ['waiting for the agent ... ok'] },
    { c, path: 'ready', label: ['就绪', 'Ready'], ms: msFor(1), out: [`${name} is running`],
      end: () => { const v = getVm(name); if (v) Object.assign(v, { state: 'running', up: 0, err: null, rec: null }); } },
  ];
}
function missingBuildFailure(name, tag) {
  return {
    at: 2, details: [], msg: [`${name} 启动失败：QEMU 构建缺失`, `${name} didn't start: its QEMU build is missing`],
    error: `QEMU build ${tag} is not installed; ${name} is pinned to it`, detail: `QEMU build ${tag} is not installed`,
    out: [`error: QEMU build ${tag} is not installed; ${name} is pinned to it`, `hint: pvm qemu install ${tag}`, `hint: or move ${name} to the default build: pvm qemu use default --vm ${name}`],
  };
}
/* what the daemon says of a VM whose cloud-init failed on its first boot */
const setupHint = (name) => `agent installation failed: cloud-init finished with status: error\nrebooting will not rerun failed cloud-init steps; inspect with \`pvm ssh ${name}\` (see /var/log/cloud-init-output.log) or recreate the VM`;
function firstBootFailure(name) {
  const hint = setupHint(name);
  const [first, second] = hint.split('\n');
  return {
    at: 20, details: [[0, 'qemu pid up (1.4s)'], [0.4, 'waiting for ssh (cloud-init running)']], msg: [`${name} 没有完成启动`, `${name} didn't finish starting`],
    error: `${name} failed: ${hint}`, detail: first, out: [`error: ${first}`, `hint: ${second}`],
    apply: () => { D().failedOnce.add(name); const v = getVm(name); if (v) Object.assign(v, { state: 'failed', rec: { kind: 'recreate', hint } }); },
  };
}
const bakeNodes = () => [stepNode('download', 'Download base image'), stepNode('prefetch', 'Prefetch packages', 44), stepNode('packages', 'Upgrade and install packages', 92), stepNode('firefox', 'Install Firefox snap', 26), stepNode('flatten', 'Flatten image', 38)];
/* bakePhases prepare an image inside `pvm create`. A build VM that an earlier
   failure kept is resumed: its base image is on disk and its packages fetched. */
function bakePhases(spec, c) {
  const d = D();
  const [distro, version] = spec.split(':');
  const file = distro === 'ubuntu' ? `ubuntu-${version}-server-cloudimg-amd64.img` : `debian-${version}-genericcloud-amd64.qcow2`;
  const at = (id) => `bake/${id}`;
  const label = ['准备镜像', 'Preparing the image'];
  const ph = [];
  if (d.keptBuilds.has(spec)) {
    ph.push({ c, path: at('download'), label, ms: 60, pre: [`resuming the build vm of ${spec} (reusing cached packages)`], doneDetail: 'cached (620 MiB)' });
    ph.push({ c, path: at('prefetch'), label, skip: 'fetched by the build VM that was kept', ms: 0 });
  } else {
    ph.push({ c, path: at('download'), label, ms: 1500, pre: [`downloading ${file}`], detail: file, m: { kind: 'bytes', total: 620 * MiB, wait: 0.12 } });
    ph.push({ c, path: at('prefetch'), label, ms: msFor(44), pre: ['fetching 340 packages'], m: { kind: 'bytes', total: 412 * MiB, detail: (fr) => `${Math.round(fr * 340)} / 340 packages (${Math.round(fr * 412)} / 412 MiB)` } });
  }
  const why = 'provision: apt-get install exited with status 100: unable to fetch some archives';
  const fails = d.bakeFail.has(spec);
  ph.push({
    c, path: at('packages'), label, ms: fails ? Math.round((msFor(92) * 412) / 615) : msFor(92), pre: ['upgrading and installing 615 packages'], m: { kind: 'packages', total: 615, upTo: fails ? 412 : 615 },
    fail: fails ? {
      error: why, detail: why, msg: [why, why],
      out: [{ k: 'e', s: 'E: Unable to fetch some archives, maybe run apt-get update or try with --fix-missing?' }, { k: 'w', s: 'build vm kept for resume; rerun to continue with cached packages, or pass --fresh to start over' }],
      apply: () => { d.bakeFail.delete(spec); d.keptBuilds.add(spec); },
    } : null,
  });
  if (fails) return ph;
  ph.push({ c, path: at('firefox'), label, ms: msFor(26), pre: ['installing the Firefox snap'], m: { kind: 'bytes', size: 180 * MiB, detail: () => 'firefox and its content snaps' } });
  ph.push({
    c, path: at('flatten'), label, ms: msFor(38), pre: ['flattening the disk'], detail: 'converting disk image', m: { kind: 'percent' }, doneDetail: '100%', out: [`prepared ${spec}`],
    end: () => { const img = d.images.find((i) => i.spec === spec); if (img) bakeDone(img); d.keptBuilds.delete(spec); },
  });
  return ph;
}
/* The steps of each program's install, and what they took on this host before.
   Codex was never installed here, so its steps have no time to expect. */
const APP_STEPS = {
  'claude-desktop': [['repository', 'APT repository', 4], ['download', 'Download packages', 21], ['install', 'Install Claude Desktop', 14]],
  firefox: [['repository', 'Package repository', 5], ['download', 'Download Firefox', 18], ['install', 'Install and connect plugs', 16]],
  'claude-code': [['repository', 'APT repository', 4], ['download', 'Download packages', 12], ['install', 'Install Claude Code', 9]],
  codex: [['download', 'Download installer', null], ['install', 'Install Codex CLI', null]],
  'team-notes': [['plugin', 'Download plugin', null], ['install', 'Install Team Notes', null]],
};
const installTree = (ids) => [...(ids.some((p) => prog(p).gui) ? [stepNode('xpra', 'Xpra app support', 14)] : []),
  ...ids.map((p) => stepNode(p, prog(p).name, null, (APP_STEPS[p] || []).map(([id, label, usual]) => stepNode(id, label, usual))))];
/* installPhases play `pvm app install`; hasWindows is true when the VM already
   has a window program, so Xpra is there */
function installPhases(vmName, ids, c, hasWindows) {
  const ph = [];
  if (ids.some((p) => prog(p).gui)) {
    ph.push(hasWindows ? { c, path: 'xpra', label: ['安装程序', 'Installing programs'], skip: 'already installed', ms: 0 }
      : { c, path: 'xpra', label: ['安装 Xpra 应用支持', 'Installing Xpra app support'], ms: msFor(14), pre: ['installing Xpra app support'] });
  }
  ids.forEach((p) => (APP_STEPS[p] || []).forEach(([id, label, usual], i, all) => ph.push({
    c, path: `${p}/${id}`, label: [`安装 ${prog(p).name}`, `Installing ${prog(p).name}`], ms: msFor(usual ?? 13), pre: [`${p}: ${label}`], out: i === all.length - 1 ? [`installed ${p}`] : [],
  })));
  ph[ph.length - 1].end = () => {
    const v = getVm(vmName);
    if (!v) return;
    ids.forEach((x) => {
      const pl = getPlugin(x);
      if (pl) pl.installed = true;
      if (prog(x).gui) {
        if (!v.apps.includes(x)) v.apps.push(x);
        if (!D().order.includes(`${v.name}/${x}`)) D().order.push(`${v.name}/${x}`);
      } else if (!v.cli.includes(x)) v.cli.push(x);
    });
  };
  return ph;
}
