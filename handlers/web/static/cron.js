// 定时任务页：5 秒局部刷新 + 抽屉表单/日志。
// 列表重建不涉及输入框与抽屉状态，可安全整块替换。
(() => {
 'use strict';
 const $ = id => document.getElementById(id);
 let filter = 'all', busy = false, taskMap = new Map();

 const esc = s => String(s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));

 function taskCard(t) {
  const failed = t.last_status === '失败';
  const last = t.last_run_at > 0
   ? t.last_run_text
   : '尚未运行';
  return `<div class="card cron-item" data-task-id="${esc(t.id)}" data-enabled="${t.enabled?1:0}" data-failed="${failed?1:0}">
<div class="row1">
<span style="font-size:0.9rem;font-weight:650;color:var(--text)">${esc(t.name)}</span>
<span class="badge" style="background:rgba(59,130,246,0.1);color:#60a5fa;border:1px solid rgba(59,130,246,0.2)">${esc(t.schedule_text)}</span>
${t.enabled?'<span class="badge badge-running">已启用</span>':'<span class="badge badge-stopped">已停用</span>'}
${t.last_status==='运行中'?'<span class="badge" style="background:rgba(245,158,11,0.12);color:#f59e0b;border:1px solid rgba(245,158,11,0.25)">运行中</span>':''}
</div>
<div class="row2">
<span>下次：<span class="cron-next" data-field="next">${esc(t.next_run_text)}</span></span>
<span>最近：<span data-field="last">${esc(last)}</span></span>
<span>超时 ${esc(t.timeout_sec)} 秒</span>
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

 function render(tasks) {
  taskMap = new Map(tasks.map(t => [t.id, t]));
  const list = $('cronList');
  if (!list) return;
  const shown = tasks.filter(visible);
  if (shown.length === 0) {
   list.innerHTML = tasks.length === 0 ? EMPTY_HTML : `<div class="empty-state card"><h3>没有符合条件的任务</h3><p>切换上方筛选条件查看其他任务。</p></div>`;
   $('cronCountAll').textContent = tasks.length;
   $('cronCountEnabled').textContent = tasks.filter(t => t.enabled).length;
   $('cronCountDisabled').textContent = tasks.filter(t => !t.enabled).length;
   $('cronCountFailed').textContent = tasks.filter(t => t.last_status === '失败').length;
   return;
  }
  list.innerHTML = shown.map(taskCard).join('');
  $('cronCountAll').textContent = tasks.length;
  $('cronCountEnabled').textContent = tasks.filter(t => t.enabled).length;
  $('cronCountDisabled').textContent = tasks.filter(t => !t.enabled).length;
  $('cronCountFailed').textContent = tasks.filter(t => t.last_status === '失败').length;
 }

 async function refresh() {
  if (busy) return;
  busy = true;
  try {
   const data = await (await LP.request('/api/cron')).json();
   render(data.tasks || []);
  } catch (e) {
   LP.toast('任务列表刷新失败：' + e.message, true);
  } finally { busy = false; }
 }

 // ---------- 抽屉 ----------

 function openDrawer(d) { if (!d.open) d.showModal(); }
 function closeDrawer(d) { if (d.open) d.close(); }

 $('newTaskBtn')?.addEventListener('click', () => openTaskDrawer(null));
 $('newTaskBtn2')?.addEventListener('click', () => openTaskDrawer(null));
 document.querySelectorAll('[data-close-drawer]').forEach(b => b.addEventListener('click', e => e.target.closest('dialog').close()));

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
   $('schedulePreview').textContent = data.ok ? '下次：' + data.next_run_text + '（' + data.schedule_text + '）' : data.error;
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
  });
  try {
   await LP.request('/api/cron/' + (form.id.value ? 'update' : 'create'), {method: 'POST', body});
   closeDrawer($('taskDrawer'));
   LP.toast(form.id.value ? '任务已更新' : '任务已创建');
   refresh();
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
  if (action === 'run') {
   try { await LP.request('/api/cron/run', {method: 'POST', body: new URLSearchParams({id})}); LP.toast('已触发执行，稍后刷新查看结果'); refresh(); }
   catch (err) { LP.toast(err.message, true); }
  } else if (action === 'edit') { openTaskDrawer(task); }
  else if (action === 'logs') { openLogDrawer(task); }
  else if (action === 'delete') {
   if (!await LP.confirm(`确定删除任务「${task.name}」？其执行日志会一并删除。`)) return;
   try { await LP.request('/api/cron/delete', {method: 'POST', body: new URLSearchParams({id})}); LP.toast('任务已删除'); refresh(); }
   catch (err) { LP.toast(err.message, true); }
  }
 });

 $('cronList').addEventListener('change', async e => {
  if (e.target.dataset.action !== 'toggle') return;
  const card = e.target.closest('.cron-item');
  try {
   await LP.request('/api/cron/toggle', {method: 'POST', body: new URLSearchParams({id: card.dataset.taskId, enabled: e.target.checked ? '1' : '0'})});
   refresh();
  } catch (err) { LP.toast(err.message, true); refresh(); }
 });

 // ---------- 日志抽屉 ----------

 let logTask = null;
 async function openLogDrawer(task) {
  logTask = task;
  $('logDrawerTitle').textContent = task.name + ' · 执行日志';
  $('logOutput').style.display = 'none';
  $('logList').innerHTML = '<p style="color:var(--text2);font-size:0.8rem">加载中…</p>';
  openDrawer($('logDrawer'));
  try {
   const data = await (await LP.request('/api/cron/logs/' + encodeURIComponent(task.id))).json();
   renderLogs(data.runs || [], null);
  } catch (err) { $('logList').innerHTML = `<p style="color:var(--red);font-size:0.8rem">${esc(err.message)}</p>`; }
 }

 function renderLogs(runs, selectedId) {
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
  refresh();
 }));

 function poll() {
  if (!document.hidden) refresh();
  setTimeout(poll, 5000);
 }
 refresh();
 setTimeout(poll, 5000);
 document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
})();
