// 定时任务页：5 秒局部刷新 + 抽屉表单/日志/时区。
// 列表重建不涉及输入框与抽屉状态，可安全整块替换。
//
// 三条与"看起来没执行"直接相关的规则（alt.24）：
//   1) 每次刷新都记时间，超过 12 秒没成功就在右上角显式报"数据未更新"，
//      绝不让一个冻结的页面继续显示过期状态（用户会据此判定任务没跑）；
//   2) 服务器时区与浏览器时区不同时，卡片灰字补一份本地时间，
//      避免把"03:00（UTC）"误读成"本地 03:00"；
//   3) 失败要在卡片上看得见（红色徽标 + 退出码），不能只躺在日志抽屉里。
(() => {
 'use strict';
 const $ = id => document.getElementById(id);
 const NOTIFY_LABEL = {1: '失败时通知', 2: '成功时通知', 3: '成功失败都通知'};

 // 命令来自脚本区时显示徽标（命令命中某脚本的运行命令）。
 function scriptBadge(cmd) {
  const hit = scriptOptions.filter(x => cmd === x.command)[0];
  if (!hit) return '';
  return `<span title="来自脚本区：${esc(hit.name)}"><i class="fa-solid fa-file-code" style="color:#8b5cf6"></i> ${esc(hit.name)}</span>`;
 }
 let filter = 'all', inflight = false, taskMap = new Map();
 let zone = null, options = [], lastOk = 0, lastError = 0;
 let scriptOptions = []; // 脚本区选项（T4）：[{name, command}]

 const esc = s => String(s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
 const browserOffset = () => -new Date().getTimezoneOffset() * 60;
 const offText = sec => {
  const sign = sec < 0 ? '-' : '+', a = Math.abs(sec);
  return sign + String(Math.floor(a / 3600)).padStart(2, '0') + ':' + String(Math.floor((a % 3600) / 60)).padStart(2, '0');
 };
 const fmtLocal = ts => {
  if (!ts) return '';
  const d = new Date(ts * 1000), p = n => String(n).padStart(2, '0');
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
 };
 // 服务器时区与浏览器不同才补本地时间，同一时区不重复显示。
 const tzDiffers = () => !!zone && zone.offset_sec !== browserOffset();

 function taskCard(t) {
  const failed = t.last_status === '失败';
  const last = t.last_run_at > 0 ? t.last_run_text : '尚未运行';
  const nextAlt = tzDiffers() && t.next_run_at > 0 ? '（本地 ' + fmtLocal(t.next_run_at) + '）' : '';
  const lastAlt = tzDiffers() && t.last_run_at > 0 ? '（本地 ' + fmtLocal(t.last_run_at) + '）' : '';
  const failBadge = failed
   ? `<span class="badge badge-failed">上次失败 · 退出码 ${esc(t.last_exit)}</span>` : '';
  const staleBadge = t.next_run_passed
   ? '<span class="badge" style="background:rgba(245,158,11,0.12);color:#f59e0b;border:1px solid rgba(245,158,11,0.25)">调度未推进</span>' : '';
  return `<div class="card cron-item" data-task-id="${esc(t.id)}" data-enabled="${t.enabled?1:0}" data-failed="${failed?1:0}">
<div class="row1">
<span style="font-size:0.9rem;font-weight:650;color:var(--text)">${esc(t.name)}</span>
<span class="badge" style="background:rgba(59,130,246,0.1);color:#60a5fa;border:1px solid rgba(59,130,246,0.2)">${esc(t.schedule_text)}</span>
${t.enabled?'<span class="badge badge-running">已启用</span>':'<span class="badge badge-stopped">已停用</span>'}
${failBadge}${staleBadge}
${t.last_status==='运行中'?'<span class="badge" style="background:rgba(245,158,11,0.12);color:#f59e0b;border:1px solid rgba(245,158,11,0.25)">运行中</span>':''}
</div>
<div class="row2">
<span>下次：<span class="cron-next" data-field="next">${esc(t.next_run_text)}</span><span class="tz-alt" data-field="next-alt">${esc(nextAlt)}</span></span>
<span>最近：<span data-field="last">${esc(last)}</span><span class="tz-alt" data-field="last-alt">${esc(lastAlt)}</span></span>
<span>超时 ${esc(t.timeout_sec)} 秒</span>
${scriptBadge(t.command)}
${t.notify_on>0?`<span title="已开启通知：${NOTIFY_LABEL[t.notify_on]||''}${t.fail_notify>1?'（连续失败 '+esc(t.fail_notify)+' 次才通知）':''}"><i class="fa-solid fa-bell" style="color:#f59e0b"></i> ${NOTIFY_LABEL[t.notify_on]||''}</span>`:''}
</div>
<div class="cmd">${esc(t.command)}</div>
<div class="row3">
<button class="btn btn-success btn-sm" data-action="run"><i class="fa-solid fa-play"></i> 立即运行</button>
<a class="btn btn-ghost btn-sm" data-action="logs"><i class="fa-solid fa-file-lines"></i> 日志</a>
<button class="btn btn-ghost btn-sm" data-action="edit"><i class="fa-solid fa-pen"></i> 编辑</button>
<label class="check-label" style="padding:0.4rem 0.6rem"><input type="checkbox" data-action="toggle" ${t.enabled?'checked':''}> 启用</label>
<button class="btn btn-danger btn-sm" data-action="delete"><i class="fa-solid fa-trash"></i> 删除</button>
</div>
</div>`;
 }

 function visible(t) {
  if (filter === 'enabled') return t.enabled;
  if (filter === 'disabled') return !t.enabled;
  if (filter === 'failed') return t.last_status === '失败';
  return true;
 }

 const EMPTY_HTML = `<div class="empty-state card"><h3>还没有定时任务</h3><p>点击右上角「新建任务」，例如每天凌晨备份或每分钟探测服务。</p><button class="btn btn-primary" id="newTaskBtn2"><i class="fa-solid fa-plus"></i> 新建任务</button></div>`;

 function counts(tasks) {
  $('cronCountAll').textContent = tasks.length;
  $('cronCountEnabled').textContent = tasks.filter(t => t.enabled).length;
  $('cronCountDisabled').textContent = tasks.filter(t => !t.enabled).length;
  $('cronCountFailed').textContent = tasks.filter(t => t.last_status === '失败').length;
 }

 function render(tasks) {
  taskMap = new Map(tasks.map(t => [t.id, t]));
  const list = $('cronList');
  if (!list) return;
  const shown = tasks.filter(visible);
  if (shown.length === 0) {
   list.innerHTML = tasks.length === 0 ? EMPTY_HTML : `<div class="empty-state card"><h3>没有符合条件的任务</h3><p>切换上方筛选条件查看其他任务。</p></div>`;
  } else {
   list.innerHTML = shown.map(taskCard).join('');
  }
  counts(tasks);
 }

 // ---------- 时区展示 ----------

 function applyZone(z) {
  if (!z) return;
  zone = z;
  if ($('tzLabel')) $('tzLabel').textContent = z.label;
  if ($('tzHelp')) $('tzHelp').textContent = z.label;
  if ($('tzCurrent')) $('tzCurrent').textContent = z.label;
  const diff = $('tzDiff');
  if (diff) {
   const mine = browserOffset();
   diff.innerHTML = mine === z.offset_sec ? ''
    : `（你的浏览器是 UTC${offText(mine)}，卡片灰字为该时刻的本地时间）`;
  }
 }

 // ---------- 数据新鲜度 ----------

 function paintFresh() {
  const el = $('cronFresh');
  if (!el) return;
  const now = Date.now();
  if (lastError && lastError > lastOk) {
   el.textContent = '⚠ 连接面板失败，正在重试…';
   el.classList.add('stale');
   return;
  }
  if (!lastOk) { el.textContent = '正在同步…'; el.classList.remove('stale'); return; }
  const age = Math.floor((now - lastOk) / 1000);
  if (age > 12) {
   el.textContent = `⚠ 数据已 ${age} 秒未更新，正在重试…`;
   el.classList.add('stale');
  } else {
   const d = new Date(lastOk), p = n => String(n).padStart(2, '0');
   el.textContent = `更新于 ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
   el.classList.remove('stale');
  }
 }
 setInterval(paintFresh, 1000);

 // ---------- 拉取 ----------

 async function fetchTasks(silent) {
  if (inflight) return;
  inflight = true;
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), 8000); // 卡住的请求不能拖死轮询
  try {
   const data = await (await LP.request('/api/cron', {signal: ac.signal})).json();
   if (data.options) options = data.options;
   applyZone(data.timezone);
   render(data.tasks || []);
   lastOk = Date.now();
   paintFresh();
  } catch (e) {
   lastError = Date.now();
   paintFresh();
   if (!silent) LP.toast('任务列表刷新失败：' + (e.name === 'AbortError' ? '请求超时' : e.message), true);
  } finally {
   clearTimeout(timer);
   inflight = false;
  }
 }

 const refresh = (silent = true) => fetchTasks(silent);

 // ---------- 脚本区选项（T4） ----------

 async function fetchScripts() {
  try {
   const data = await (await LP.request('/api/scripts')).json();
   scriptOptions = data.scripts || [];
   const sel = $('scriptSelect');
   if (sel) {
    const cur = sel.value;
    sel.innerHTML = '<option value="">— 不使用脚本（手写命令）—</option>' +
     scriptOptions.map(x => `<option value="${esc(x.name)}">${esc(x.name)}（${esc(x.command)}）</option>`).join('');
    if (cur) sel.value = cur;
   }
  } catch (e) { /* 脚本区拉取失败不阻塞任务页 */ }
 }

 $('scriptSelect')?.addEventListener('change', e => {
  const hit = scriptOptions.filter(x => x.name === e.target.value)[0];
  if (hit) $('taskForm').command.value = hit.command;
 });

 // ---------- 抽屉 ----------

 function openDrawer(d) { if (!d.open) d.showModal(); }
 function closeDrawer(d) { if (d.open) d.close(); }

 document.addEventListener('click', e => {
  const b = e.target.closest('[data-close-drawer]');
  if (b) { const d = b.closest('dialog'); if (d) closeDrawer(d); }
 });
 $('newTaskBtn')?.addEventListener('click', () => openTaskDrawer(null));
// 空状态里的「新建任务」是局部刷新时插入的，只能事件委托绑定。
document.addEventListener('click', e => { if (e.target.closest('#newTaskBtn2')) openTaskDrawer(null); });

 function openTaskDrawer(task) {
  const form = $('taskForm');
  form.reset();
  $('schedulePreview').textContent = '';
  $('taskDrawerTitle').textContent = task ? '编辑任务' : '新建任务';
  if (task) {
   form.id.value = task.id;
   form.name.value = task.name;
   form.schedule.value = task.schedule;
   form.command.value = task.command;
   form.timeout_sec.value = task.timeout_sec;
   form.notify_on.value = String(task.notify_on || 0);
   form.fail_notify.value = task.fail_notify || 1;
   // 任务命令若来自脚本区（命令等于某脚本的运行命令），预选中它。
   const hit = scriptOptions.filter(x => task.command === x.command)[0];
   if ($('scriptSelect')) $('scriptSelect').value = hit ? hit.name : '';
   previewSchedule();
  }
  openDrawer($('taskDrawer'));
  form.name.focus();
 }

 // ---------- 表达式预览 ----------

 let previewTimer = null;
 async function previewSchedule() {
  const schedule = $('taskForm').schedule.value.trim();
  $('schedulePreview').textContent = '计算中…';
  try {
   const data = await (await LP.request('/api/cron/preview?schedule=' + encodeURIComponent(schedule))).json();
   if (!data.ok) { $('schedulePreview').textContent = data.error; return; }
   const tzText = data.timezone ? '，' + data.timezone.label : '';
   const localAlt = data.timezone && data.next_run_at && data.timezone.offset_sec !== browserOffset()
    ? '（本地 ' + fmtLocal(data.next_run_at) + '）' : '';
   $('schedulePreview').textContent = `下次：${data.next_run_text}${localAlt}（${data.schedule_text}${tzText}）`;
  } catch (e) { $('schedulePreview').textContent = ''; }
 }

 $('taskForm').schedule.addEventListener('input', () => {
  clearTimeout(previewTimer);
  previewTimer = setTimeout(previewSchedule, 400);
 });
 document.querySelectorAll('.preset-btn').forEach(b => b.addEventListener('click', () => {
  $('taskForm').schedule.value = b.dataset.preset;
  previewSchedule();
 }));

 $('taskForm').addEventListener('submit', async e => {
  e.preventDefault();
  const form = e.target;
  const body = new URLSearchParams({
   id: form.id.value, name: form.name.value, schedule: form.schedule.value,
   command: form.command.value, timeout_sec: form.timeout_sec.value,
   notify_on: form.notify_on.value, fail_notify: form.fail_notify.value,
  });
  if ($('scriptSelect')) $('scriptSelect').value = '';
  try {
   await LP.request('/api/cron/' + (form.id.value ? 'update' : 'create'), {method: 'POST', body});
   closeDrawer($('taskDrawer'));
   LP.toast(form.id.value ? '任务已更新' : '任务已创建');
   refresh(false);
  } catch (err) { LP.toast(err.message, true); }
 });

 // ---------- 时区抽屉 ----------

$('tzBtn')?.addEventListener('click', () => {
  const sel = $('tzSelect');
  const cur = zone ? zone.timezone : '';
  const follow = `<option value="">跟随服务器本地时区${zone ? '（' + esc(zone.abbr) + '）' : ''}</option>`;
  const opts = options.map(o => `<option value="${esc(o.name)}">${esc(o.label)}</option>`).join('');
  // 当前若是候选列表之外的时区（自定义 IANA 名），补一个选项让它能被选中
  const custom = cur && !options.some(o => o.name === cur)
   ? `<option value="${esc(cur)}">${esc(cur)}（自定义）</option>` : '';
  sel.innerHTML = follow + opts + custom;
  sel.value = cur;
  openDrawer($('tzDrawer'));
});

 $('tzSaveBtn')?.addEventListener('click', async () => {
  try {
   const res = await LP.request('/api/cron/timezone', {method: 'POST', body: new URLSearchParams({timezone: $('tzSelect').value})});
   const data = await res.json();
   if (data.options) options = data.options;
   applyZone(data.timezone);
   if (data.tasks) { render(data.tasks); lastOk = Date.now(); paintFresh(); }
   closeDrawer($('tzDrawer'));
   LP.toast('时区已切换为 ' + (data.timezone ? data.timezone.label : ''));
   refresh(false);
  } catch (err) { LP.toast(err.message, true); }
 });

 // ---------- 列表事件（委托，重建不丢） ----------

 $('cronList').addEventListener('click', async e => {
  const btn = e.target.closest('[data-action]');
  if (!btn) return;
  const card = btn.closest('.cron-item');
  if (!card) return;
  const id = card.dataset.taskId;
  const action = btn.dataset.action;
  const task = taskMap.get(id);
  if (!task) return;
  if (action === 'run') {
   try { await LP.request('/api/cron/run', {method: 'POST', body: new URLSearchParams({id})}); LP.toast('已触发执行，稍后刷新查看结果'); refresh(false); }
   catch (err) { LP.toast(err.message, true); }
  } else if (action === 'edit') { openTaskDrawer(task); }
  else if (action === 'logs') { openLogDrawer(task); }
  else if (action === 'delete') {
   if (!await LP.confirm(`确定删除任务「${task.name}」？其执行日志会一并删除。`)) return;
   try { await LP.request('/api/cron/delete', {method: 'POST', body: new URLSearchParams({id})}); LP.toast('任务已删除'); refresh(false); }
   catch (err) { LP.toast(err.message, true); }
  }
 });

 $('cronList').addEventListener('change', async e => {
  if (e.target.dataset.action !== 'toggle') return;
  const card = e.target.closest('.cron-item');
  try {
   await LP.request('/api/cron/toggle', {method: 'POST', body: new URLSearchParams({id: card.dataset.taskId, enabled: e.target.checked ? '1' : '0'})});
   refresh(false);
  } catch (err) { LP.toast(err.message, true); refresh(false); }
 });

 // ---------- 日志抽屉 ----------

 let logTask = null;
 async function openLogDrawer(task) {
  logTask = task;
  $('logDrawerTitle').textContent = task.name + ' · 执行日志';
  $('logOutput').style.display = 'none';
  $('logCount').textContent = '…';
  $('logList').innerHTML = '<p style="color:var(--text2);font-size:0.8rem">加载中…</p>';
  openDrawer($('logDrawer'));
  try {
   const data = await (await LP.request('/api/cron/logs/' + encodeURIComponent(task.id))).json();
   renderLogs(data.runs || [], null);
  } catch (err) { $('logList').innerHTML = `<p style="color:var(--red);font-size:0.8rem">${esc(err.message)}</p>`; }
 }

 function renderLogs(runs, selectedId) {
  $('logCount').textContent = runs.length;
  $('logList').innerHTML = runs.length === 0
   ? '<p style="color:var(--text2);font-size:0.8rem">还没有执行记录，点「立即运行」触发一次。</p>'
   : runs.map(run => `<div class="log-item ${selectedId === run.task_id + run.started_at ? 'selected' : ''}" data-run="${esc(run.task_id + run.started_at)}">
<span style="font-weight:600;color:var(--text)">${run.status === '成功' ? '✔' : '✖'} ${esc(run.started_at ? new Date(run.started_at * 1000).toLocaleString('zh-CN', {hour12:false}) : '')}</span>
<span style="color:var(--text2)"> · 耗时 ${run.duration_sec}s · 退出码 ${run.exit_code}${run.truncated ? ' · 输出已截断' : ''}</span>
</div>`).join('');
  $('logList').dataset.runs = JSON.stringify(runs);
 }

 $('logList').addEventListener('click', e => {
  const item = e.target.closest('.log-item');
  if (!item) return;
  const runs = JSON.parse($('logList').dataset.runs || '[]');
  const run = runs.find(r => (r.task_id + r.started_at) === item.dataset.run);
  if (!run) return;
  document.querySelectorAll('.log-item').forEach(el => el.classList.remove('selected'));
  item.classList.add('selected');
  const out = $('logOutput');
  out.style.display = 'block';
  out.textContent = `# ${run.task_name} · ${run.status} · 退出码 ${run.exit_code}\n${(run.output || '').slice(0, 16000)}`;
 });

 $('clearLogsBtn').addEventListener('click', async () => {
  if (!logTask) return;
  if (!await LP.confirm('确定清空该任务的全部执行日志？')) return;
  try {
   await LP.request('/api/cron/logs/clear/' + encodeURIComponent(logTask.id), {method: 'POST'});
   $('logOutput').style.display = 'none';
   renderLogs([], null);
   LP.toast('日志已清空');
  } catch (err) { LP.toast(err.message, true); }
 });

 // ---------- 筛选与轮询 ----------

 document.querySelectorAll('[data-cron-filter]').forEach(tab => tab.addEventListener('click', () => {
  filter = tab.dataset.cronFilter;
  document.querySelectorAll('[data-cron-filter]').forEach(x => x.setAttribute('aria-selected', String(x === tab)));
  refresh(false);
 }));

 function poll() {
  if (!document.hidden) refresh(true);
  setTimeout(poll, 5000);
 }

 refresh(false);
 fetchScripts();
 setTimeout(poll, 5000);
 document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(true); });
 // 从 bfcache 恢复时页面 DOM 还是旧的、定时器刚解冻，必须立刻拉一次；
 // 否则会出现"卡片停在昨天的时间、最近显示尚未运行"的假象（alt.24 排查现场）。
 window.addEventListener('pageshow', e => { if (e.persisted) refresh(true); });
 window.addEventListener('focus', () => refresh(true));
})();
