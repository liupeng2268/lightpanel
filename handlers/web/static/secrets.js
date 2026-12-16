// 密钥管理页：8 秒局部刷新 + 新建/编辑抽屉。
//
// 三条设计约束（与 /cron 页保持一致，避免两套交互逻辑）：
//   1) 列表整块重建时不涉及输入框与抽屉状态，可安全替换；
//   2) 任何 fetch 后插入的 form 必须重注入 CSRF（LP.injectCSRF），
//      否则新插入的按钮点了没反应，且前端不会有任何报错（只有后端 403）；
//   3) 页面自证新鲜度：超过 12 秒没刷新成功就显式报"数据未更新"，
//      绝不让一个冻结的页面继续显示"正常"（用户会据此以为密钥还在）。
(() => {
 'use strict';
 const $ = id => document.getElementById(id);
 let inflight = false, lastOk = 0, lastError = 0, itemMap = new Map();

 const esc = s => String(s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));

 function itemCard(it) {
  const status = it.decryptable
   ? '<span class="sec-badge ok">可解密</span>'
   : `<span class="sec-badge bad">不可用</span><span class="warn-inline">${esc(it.note || '')}</span>`;
  return `<div class="card sec-item" data-name="${esc(it.name)}">
<div class="sec-main">
<div class="sec-name">${esc(it.name)}</div>
<div class="sec-meta">
<span class="sec-val">${esc(it.preview || '***')}</span>
${status}
<span>更新于 ${esc(it.updated_text || '—')}</span>
</div>
</div>
<div class="sec-actions">
<button class="btn btn-ghost btn-sm" data-action="edit"><i class="fa-solid fa-pen"></i> 编辑</button>
<button class="btn btn-danger btn-sm" data-action="delete"><i class="fa-solid fa-trash"></i> 删除</button>
</div>
</div>`;
 }

 const EMPTY_HTML = `<div class="empty-state card"><h3>还没有密钥变量</h3><p>例如把 API Token 存为 <code>API_TOKEN</code>，任务里直接写 <code>$API_TOKEN</code>，就不必把凭据贴进命令。</p><button class="btn btn-primary" id="newSecretBtn2"><i class="fa-solid fa-plus"></i> 新建变量</button></div>`;

 function render(items) {
  itemMap = new Map(items.map(it => [it.name, it]));
  const list = $('secList');
  if (!list) return;
  list.innerHTML = items.length ? items.map(itemCard).join('') : EMPTY_HTML;
 }

 // 新鲜度指示：与 /cron 同口径（>12s 转红）。
 function paintFresh() {
  const el = $('secFresh');
  if (!el) return;
  if (lastError && lastError > lastOk) { el.textContent = '⚠ 连接面板失败，正在重试…'; el.style.color = 'var(--red)'; return; }
  if (!lastOk) { el.textContent = '正在同步…'; return; }
  const age = Math.floor((Date.now() - lastOk) / 1000);
  if (age > 12) { el.textContent = `⚠ 数据已 ${age} 秒未更新，正在重试…`; el.style.color = 'var(--red)'; return; }
  const d = new Date(lastOk), p = n => String(n).padStart(2, '0');
  el.textContent = `更新于 ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
  el.style.color = 'var(--text2)';
 }
 setInterval(paintFresh, 1000);

 async function fetchList(silent) {
  if (inflight) return;
  inflight = true;
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), 8000); // 卡住的请求不能拖死轮询
  try {
   const data = await (await LP.request('/api/secrets', {signal: ac.signal})).json();
   render(data.items || []);
   lastOk = Date.now();
   paintFresh();
  } catch (e) {
   lastError = Date.now();
   paintFresh();
   if (!silent) LP.toast('密钥列表刷新失败：' + (e.name === 'AbortError' ? '请求超时' : e.message), true);
  } finally {
   clearTimeout(timer);
   inflight = false;
  }
 }

 const refresh = (silent = true) => fetchList(silent);

 // ---------- 抽屉 ----------

 function openDrawer(d) { if (!d.open) d.showModal(); }
 function closeDrawer(d) { if (d.open) d.close(); }

 document.addEventListener('click', e => {
  const b = e.target.closest('[data-close-drawer]');
  if (b) { const d = b.closest('dialog'); if (d) closeDrawer(d); }
 });

 function openSecretDrawer(item) {
  const form = $('secretForm');
  form.reset();
  $('secretDrawerTitle').textContent = item ? '编辑变量' : '新建变量';
  $('secretHint').textContent = item
   ? '留空表示保持原值不变；改名会重新加密（密文绑定变量名）。'
   : '值保存后不可再次查看，只能覆盖。';
  if (item) {
   form.original_name.value = item.name;
   form.name.value = item.name;
   form.value.placeholder = '留空则保持原值不变';
  } else {
   form.value.placeholder = '粘贴密钥内容';
  }
  openDrawer($('secretDrawer'));
  form.name.focus();
 }

 $('newSecretBtn')?.addEventListener('click', () => openSecretDrawer(null));
 // 空状态里的按钮是局部刷新时插入的，只能事件委托绑定。
 document.addEventListener('click', e => { if (e.target.closest('#newSecretBtn2')) openSecretDrawer(null); });

 $('secretForm').addEventListener('submit', async e => {
  e.preventDefault();
  const form = e.target;
  const body = new URLSearchParams({
   original_name: form.original_name.value,
   name: form.name.value.trim(),
   value: form.value.value,
  });
  try {
   await LP.request('/api/secrets/save', {method: 'POST', body});
   closeDrawer($('secretDrawer'));
   LP.toast(form.original_name.value ? '变量已更新' : '变量已创建');
   refresh(false);
  } catch (err) { LP.toast(err.message, true); }
 });

 // ---------- 列表事件（委托，重建不丢） ----------

 $('secList').addEventListener('click', async e => {
  const btn = e.target.closest('[data-action]');
  if (!btn) return;
  const card = btn.closest('.sec-item');
  if (!card) return;
  const name = card.dataset.name;
  const item = itemMap.get(name);
  if (!item) return;
  if (btn.dataset.action === 'edit') { openSecretDrawer(item); return; }
  if (btn.dataset.action === 'delete') {
   if (!await LP.confirm(`确定删除变量「${name}」？使用它的任务会因缺少该变量而失败。`)) return;
   try {
    await LP.request('/api/secrets/delete', {method: 'POST', body: new URLSearchParams({name})});
    LP.toast('变量已删除');
    refresh(false);
   } catch (err) { LP.toast(err.message, true); }
  }
 });

 // ---------- 轮询 ----------

 function poll() {
  if (!document.hidden) refresh(true);
  setTimeout(poll, 8000);
 }

 refresh(false);
 setTimeout(poll, 8000);
 document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(true); });
 // bfcache 恢复时 DOM 还是旧的、定时器刚解冻，必须立刻拉一次，
 // 否则会停在"密钥还在"的过期画面上。
 window.addEventListener('pageshow', e => { if (e.persisted) refresh(true); });
 window.addEventListener('focus', () => refresh(true));
})();