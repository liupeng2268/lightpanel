// 系统监控页的 5 秒局部刷新。
// 此前该页用 location.reload() 整页重载，代价是滚动位置丢失、无法选中复制文本，
// 且每次都要重跑模板渲染与全进程遍历。改为只取 JSON 并更新 DOM。
(() => {
 'use strict';
 const $ = id => document.getElementById(id);
 let busy = false, lastOrder = '';
 // 筛选状态：owner 为空表示「全部」，query 为空表示不过滤。
 // 只隐藏行、不删行——增量更新与滚动位置都依赖行节点仍然存在。
 let filter = { owner: '', query: '' };

 // 进程行只在不存在时创建：复用服务端首屏渲染的行，
 // 避免整表重建后 CSRF token 丢失与滚动跳动。
 function buildRow(p) {
  const tr = document.createElement('tr');
  tr.dataset.pid = p.pid;
  const cells = [];
  for (let i = 0; i < 6; i++) cells.push(tr.appendChild(document.createElement('td')));
  cells[3].style.cssText = 'font-variant-numeric:tabular-nums;white-space:nowrap';
  const form = document.createElement('form');
  form.action = '/kill/' + p.pid;
  form.method = 'post';
  const btn = document.createElement('button');
  btn.className = 'btn';
  btn.style.cssText = 'padding:0.3rem 0.8rem;font-size:0.7rem;background:#ef4444;color:#fff;border:none;border-radius:7px;cursor:pointer';
  btn.textContent = '关闭';
  btn.addEventListener('click', e => {
   if (!confirm('确定关闭进程 ' + p.name + ' (PID: ' + p.pid + ') 吗？')) e.preventDefault();
  });
  form.append(btn);
  cells[5].append(form);
  return tr;
 }

 function writeCells(tr, p) {
  const c = tr.children;
  c[0].textContent = p.name || '';
  c[1].textContent = p.pid;
  c[2].textContent = Number(p.cpu || 0).toFixed(1) + '%';
  c[3].textContent = p.mem_text || '';
  c[4].textContent = p.owner || '';
 }

 function renderProcs(procs) {
  const body = $('procBody');
  if (!body) return;
  const wrap = body.closest('.proc-wrap');
  const top = wrap ? wrap.scrollTop : 0;
  const known = new Map();
  [...body.children].forEach(tr => known.set(Number(tr.dataset.pid), tr));
  const keep = new Set(procs.map(p => p.pid));
  // 先摘掉已退出的进程行，再补齐新增行
  known.forEach((tr, pid) => { if (!keep.has(pid)) { tr.remove(); known.delete(pid); } });
  let added = false;
  procs.forEach(p => {
   let tr = known.get(p.pid);
   if (!tr) { tr = buildRow(p); known.set(p.pid, tr); added = true; }
   writeCells(tr, p);
  });
  // 顺序变了才重排：节点先收进 fragment 再按新顺序放回，
  // 保证只触发一次布局，且不重建节点（事件与 token 都保留）。
  const order = procs.map(p => p.pid).join(',');
  if (order !== lastOrder) {
   const frag = document.createDocumentFragment();
   procs.forEach(p => { const tr = known.get(p.pid); if (tr) frag.append(tr); });
   body.append(frag);
   lastOrder = order;
  }
  // 新建的行还没有 csrf_token：shell.js 只在 DOMContentLoaded 注入过一次。
  if (added) LP.injectCSRF(body);
  if (wrap) wrap.scrollTop = top;
  applyFilter();
 }

 // applyFilter 只切 tr.hidden，不动 DOM 结构：
 // 删行会让 renderProcs 的增量复用失配（行没了就每次重建，滚动位置与选中文本都会丢）。
 // 过滤条件从行自身单元格读（名称 / 归属），不额外维护一份数据副本——
 // 否则刷新后行内容与副本可能不一致，筛选结果就成了假象。
 function applyFilter() {
  const body = $('procBody');
  if (!body) return;
  const q = filter.query.trim().toLowerCase();
  let shown = 0;
  const rows = [...body.children];
  rows.forEach(tr => {
   const name = (tr.children[0] ? tr.children[0].textContent : '').toLowerCase();
   const pid = String(tr.dataset.pid || '');
   const owner = tr.children[4] ? tr.children[4].textContent.trim() : '';
   const hitQuery = !q || name.indexOf(q) >= 0 || pid === q || pid.indexOf(q) === 0;
   const hitOwner = !filter.owner || owner === filter.owner;
   const visible = hitQuery && hitOwner;
   tr.hidden = !visible;
   if (visible) shown++;
  });
  const stat = $('procFilterStat');
  if (stat) {
   const active = q || filter.owner;
   stat.textContent = active ? '匹配 ' + shown + ' / ' + rows.length + ' 个进程' : '';
  }
  const empty = $('procEmpty');
  if (empty) empty.hidden = !(rows.length > 0 && shown === 0);
 }

 function renderHost(data) {
  document.querySelectorAll('[data-host-metric]').forEach(el => {
   const key = el.dataset.hostMetric, value = data[key];
   if (typeof value !== 'number') return;
   el.textContent = LP.PERCENT_KEYS.has(key) ? LP.fixed(value) : value;
  });
 }

 function setStatus(text) {
  const status = $('refreshStatus');
  if (status) status.textContent = text;
 }

 async function refresh() {
  if (busy) return;
  busy = true;
  try {
   const data = await (await LP.request('/api/system')).json();
   renderHost(data);
   LP.refreshContainer(data.container);
   renderProcs(data.procs || []);
   setStatus('更新于 ' + new Date().toLocaleTimeString('zh-CN', {hour12: false}) + ' · 按内存降序 · 括号内为占容器限额比例 · 每 5 秒局部更新');
  } catch (e) {
   setStatus('连接中断，稍后重试');
  } finally {
   busy = false;
  }
 }

// 首次不立即刷新：首屏刚渲染完，再取一次拿到的几乎是同一份数据；
// 且 CPU 列是差分采样，间隔太短算不出有效值。
function poll() {
  if (!document.hidden) refresh();
  setTimeout(poll, 5000);
}
setTimeout(poll, 5000);
document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });

// ---------- 进程筛选 ----------
// 输入即过滤（无防抖）：进程表最多几百行，逐行改 hidden 远比一次网络往返便宜。
const search = $('procSearch');
if (search) {
  search.addEventListener('input', () => {
    filter.query = search.value;
    applyFilter();
  });
  // 用 search 事件兜住浏览器自带的「清除」按钮（Chrome 的 ✕ 只发 search 不发 input）。
  search.addEventListener('search', () => {
    filter.query = search.value;
    applyFilter();
  });
}

const chips = $('procOwnerChips');
if (chips) {
  chips.addEventListener('click', e => {
    const btn = e.target.closest('[data-owner]');
    if (!btn) return;
    filter.owner = btn.dataset.owner || '';
    chips.querySelectorAll('[data-owner]').forEach(el => {
      el.classList.toggle('active', el === btn);
    });
    applyFilter();
  });
}
})();
