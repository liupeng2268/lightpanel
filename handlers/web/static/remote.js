/* 节点互联页（C3）：节点列表、登记抽屉、探活、远程执行、审计显示。 */
(() => {
  'use strict';
  const $ = id => document.getElementById(id);
  const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  let state = { nodes: [], enabled: false, accept_exec: false, token_ready: true };

  function fmtState(n) {
    if (n.probe_ok) return '<span class="rm-state ok">在线 · ' + esc(n.version || '') + '</span>';
    if (n.probe_text && n.probe_text.indexOf('未探活') === 0) return '<span class="rm-state idle">未探活</span>';
    return '<span class="rm-state bad">' + esc(n.probe_text) + '</span>';
  }

  function renderNodes() {
    const box = $('rm-list');
    if (!box) return;
    if (!state.nodes.length) {
      box.innerHTML = '<div class="rm-banner info"><i class="fa-solid fa-circle-info"></i><div>还没有登记节点。点右上角「登记节点」填入另一台面板的地址与令牌。</div></div>';
      return;
    }
    box.innerHTML = state.nodes.map(n => (
      '<div class="rm-node card" data-id="' + esc(n.id) + '">' +
        '<div class="rm-main">' +
          '<div class="rm-name">' + esc(n.name) + '</div>' +
          '<div class="rm-meta"><span class="rm-url">' + esc(n.url) + '</span>' + fmtState(n) + '</div>' +
        '</div>' +
        '<div class="rm-actions">' +
          '<button class="icon-btn" data-act="probe" title="探活"><i class="fa-solid fa-satellite-dish"></i></button>' +
          '<button class="icon-btn danger" data-act="del" title="删除"><i class="fa-solid fa-trash"></i></button>' +
        '</div>' +
      '</div>'
    )).join('');
  }

  function renderAudit(logs) {
    const box = $('rm-audit');
    if (!box) return;
    if (!logs || !logs.length) {
      box.innerHTML = '<div class="rm-audit-row">暂无审计记录</div>';
      return;
    }
    box.innerHTML = logs.map(a => (
      '<div class="rm-audit-row">' +
        '<div>' + esc(a.at_text) + ' · ' + (a.dir === 'inbound' ? '入站' : '出站') +
        (a.node ? ' → ' + esc(a.node) : '') + ' · ' + esc(a.status) +
        (a.exit ? '（退出码 ' + a.exit + '）' : '') + ' · ' + a.dur_ms + ' ms</div>' +
        '<div class="rm-audit-cmd">' + esc(a.command) + '</div>' +
      '</div>'
    )).join('');
  }

  function renderTotal() {
    const el = $('rm-total');
    if (el) el.textContent = '已登记 ' + state.nodes.length + ' 个节点 · 入站执行' + (state.accept_exec ? '已开启' : '未开启') +
      ' · 并发上限 ' + state.max_conc;
  }

  async function load() {
    try {
      const res = await LP.request('/api/remote/nodes');
      const data = await res.json();
      state.nodes = data.nodes || [];
      state.enabled = !!data.enabled;
      state.accept_exec = !!data.accept_exec;
      state.token_ready = data.token_ready !== false;
      state.max_conc = data.max_conc || 0;
      renderNodes();
      renderTotal();
      const audit = await LP.request('/api/remote/audit');
      renderAudit((await audit.json()).logs || []);
      const el = $('rm-updated');
      if (el) el.textContent = '更新于 ' + new Date().toLocaleTimeString('zh-CN', { hour12: false });
    } catch (e) {
      LP.toast('刷新失败：' + (e && e.message ? e.message : '网络错误'), 'err');
    }
  }

  function openDrawer() {
    const d = $('rm-drawer');
    const f = $('rm-form');
    if (f) f.reset();
    if (d && !d.open) d.showModal();
  }
  function closeDrawer() {
    const d = $('rm-drawer');
    if (d && d.open) d.close();
  }

  async function saveNode(e) {
    e.preventDefault();
    const form = e.target;
    const body = new URLSearchParams({
      name: form.name.value.trim(), url: form.url.value.trim(), token: form.token.value,
    });
    const res = await LP.request('/api/remote/node/add', { method: 'POST', body });
    const data = await res.json().catch(() => ({}));
    if (!data.ok) { LP.toast(data.error || '保存失败', 'err'); return; }
    LP.toast('已登记');
    closeDrawer();
    await load();
    const sel = $('rm-exec-node');
    if (sel && data.id) sel.value = data.id;
  }

  async function probe(id) {
    LP.toast('正在探活…');
    const res = await LP.request('/api/remote/probe', { method: 'POST', body: new URLSearchParams({ id }) });
    const data = await res.json().catch(() => ({}));
    if (!data.ok) { LP.toast('探活失败：' + (data.error || data.message || '不可达'), 'err'); await load(); return; }
    LP.toast('在线' + (data.version ? ' · ' + data.version : ''));
    await load();
  }

  async function del(id, name) {
    if (!confirm('删除节点「' + name + '」？只删除本面板的登记与令牌，不影响对方面板。')) return;
    const res = await LP.request('/api/remote/node/delete', { method: 'POST', body: new URLSearchParams({ id }) });
    const data = await res.json().catch(() => ({}));
    if (!data.ok) { LP.toast(data.error || '删除失败', 'err'); return; }
    LP.toast('已删除');
    await load();
  }

  async function dispatch() {
    const node = $('rm-exec-node');
    const cmd = $('rm-exec-cmd');
    const sec = $('rm-exec-sec');
    const out = $('rm-exec-out');
    if (!node || !node.value) { LP.toast('请先登记并选择节点', 'err'); return; }
    const command = cmd.value.trim();
    if (!command) { LP.toast('命令不能为空', 'err'); return; }
    out.textContent = '执行中…';
    try {
      const body = new URLSearchParams({ id: node.value, command, seconds: sec.value || '' });
      const res = await LP.request('/api/remote/dispatch', { method: 'POST', body });
      const data = await res.json().catch(() => ({}));
      if (!data.ok) {
        out.textContent = '失败：' + (data.error || '对端拒绝');
      } else {
        out.textContent = (data.output || '（无输出）') + (data.truncated ? '\n…输出已截断' : '');
      }
    } catch (err) {
      out.textContent = '请求失败：' + (err && err.message ? err.message : '网络错误');
    }
    await load();
  }

  const list = $('rm-list');
  if (list) {
    list.addEventListener('click', e => {
      const btn = e.target.closest('[data-act]');
      const item = btn ? btn.closest('[data-id]') : null;
      if (!btn || !item) return;
      const id = item.dataset.id;
      const name = (item.querySelector('.rm-name') || {}).textContent || '';
      if (btn.dataset.act === 'probe') probe(id);
      else if (btn.dataset.act === 'del') del(id, name);
    });
  }
  document.addEventListener('click', e => {
    if (e.target.closest('[data-close-drawer]')) closeDrawer();
  });
  $('rm-add')?.addEventListener('click', openDrawer);
  $('rm-refresh')?.addEventListener('click', load);
  $('rm-form')?.addEventListener('submit', saveNode);
  $('rm-exec-go')?.addEventListener('click', dispatch);
  $('rm-drawer')?.addEventListener('cancel', e => { e.preventDefault(); closeDrawer(); });

  load();
  setInterval(() => { if (!document.hidden) load(); }, 10000);
})();
