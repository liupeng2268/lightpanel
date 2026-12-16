/* 脚本区（T4）：文件列表、在线编辑（Tab 缩进 + Ctrl+S）、上传、下载、删除。
   与 T1 的打通：定时任务抽屉里「从脚本区选择」会 fetch 本页同一接口。 */
(function () {
  'use strict';
  var LP = window.LP;
  var csrf = LP.csrf();

  var state = { scripts: [], total: 0, maxTotal: 0, editing: null };

  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }

  function fmtSize(n) {
    if (!n) return '0 B';
    if (n < 1024) return n + ' B';
    if (n < 1048576) return (n / 1024).toFixed(1) + ' KB';
    return (n / 1048576).toFixed(1) + ' MB';
  }

  function fmtTime(unix) {
    if (!unix) return '—';
    var d = new Date(unix * 1000);
    var p = function (n) { return (n < 10 ? '0' : '') + n; };
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }

  function renderList() {
    var box = document.getElementById('scr-list');
    if (!state.scripts.length) {
      box.innerHTML = '<div class="scr-banner info"><i class="fa-solid fa-circle-info"></i><div>脚本区还是空的。点右上角「新建脚本」写第一个，或「上传文件」把已有的传上来。</div></div>';
      return;
    }
    box.innerHTML = state.scripts.map(function (s) {
      return '<div class="scr-item card" data-name="' + esc(s.name) + '">' +
        '<div class="scr-main">' +
          '<div class="scr-name">' + esc(s.name) + ' <span class="scr-badge lang">' + esc(s.lang) + '</span></div>' +
          '<div class="scr-meta"><span>' + fmtSize(s.size) + '</span><span>更新于 ' + esc(fmtTime(s.updated)) + '</span></div>' +
        '</div>' +
        '<div class="scr-actions">' +
          '<button class="icon-btn" data-act="edit" title="编辑"><i class="fa-solid fa-pen"></i></button>' +
          '<button class="icon-btn" data-act="download" title="下载"><i class="fa-solid fa-download"></i></button>' +
          '<button class="icon-btn danger" data-act="del" title="删除"><i class="fa-solid fa-trash"></i></button>' +
        '</div>' +
      '</div>';
    }).join('');
  }

  function renderTotal() {
    var el = document.getElementById('scr-total');
    if (state.maxTotal > 0) {
      var pct = Math.min(100, state.total / state.maxTotal * 100);
      el.textContent = '已用 ' + fmtSize(state.total) + ' / ' + fmtSize(state.maxTotal) +
        '（' + pct.toFixed(0) + '%）' + (pct > 85 ? ' · 接近上限' : '');
    } else {
      el.textContent = '已用 ' + fmtSize(state.total);
    }
  }

  // ---------- 编辑抽屉 ----------

  function openEditor(script) {
    state.editing = script || null;
    var form = document.getElementById('ed-form');
    form.reset();
    form.name.value = script ? script.name : '';
    form.content.value = script ? loadContent(script.name) : '';
    document.getElementById('ed-title').textContent = script ? '编辑 ' + script.name : '新建脚本';
    updateCount();
    document.getElementById('ed-drawer').classList.add('open');
    document.getElementById('ed-bd').classList.add('open');
    if (!script) form.name.focus();
  }

  function closeEditor() {
    document.getElementById('ed-drawer').classList.remove('open');
    document.getElementById('ed-bd').classList.remove('open');
    state.editing = null;
  }

  // 内容缓存：编辑器打开时拉一次全文，保存走后端覆盖。
  var contentCache = {};
  function loadContent(name) {
    if (contentCache[name] !== undefined) return contentCache[name];
    return '';
  }

  async function fetchContent(name) {
    var res = await LP.request('/api/scripts/download?name=' + encodeURIComponent(name));
    if (res.ok) contentCache[name] = await res.text();
    return contentCache[name] || '';
  }

  function updateCount() {
    var ta = document.querySelector('#ed-form [name=content]');
    var text = ta.value;
    var lines = text.split('\n').length;
    document.getElementById('ed-count').textContent = text.length + ' 字符 · ' + lines + ' 行';
  }

  // Tab 缩进：插入 4 空格而不是跳走焦点（textarea 默认行为会丢编辑位置）。
  function editorTab(e) {
    if (e.key !== 'Tab') return;
    e.preventDefault();
    var ta = e.target;
    var s = ta.selectionStart, en = ta.selectionEnd;
    ta.value = ta.value.slice(0, s) + '    ' + ta.value.slice(en);
    ta.selectionStart = ta.selectionEnd = s + 4;
    updateCount();
  }

  async function saveScript(e) {
    e.preventDefault();
    var form = e.target;
    var name = form.name.value.trim();
    if (!name) { LP.toast('请填写文件名', 'err'); return; }
    var res = await LP.request('/api/scripts/save', {
      method: 'POST', headers: { 'X-CSRF-Token': csrf },
      body: new URLSearchParams({ name: name, content: form.content.value }),
    });
    if (!res.ok) { LP.toast((await res.json().catch(function () { return {}; })).error || '保存失败', 'err'); return; }
    contentCache[name] = form.content.value;
    LP.toast('已保存');
    closeEditor();
    await load();
  }

  function downloadScript(name) {
    window.location.href = '/api/scripts/download?name=' + encodeURIComponent(name);
  }

  async function deleteScript(name) {
    if (!confirm('删除脚本「' + name + '」？引用它的定时任务命令不会自动更新，需手工核对。')) return;
    var res = await LP.request('/api/scripts/delete', {
      method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: new URLSearchParams({ name: name }),
    });
    if (!res.ok) { LP.toast((await res.json().catch(function () { return {}; })).error || '删除失败', 'err'); return; }
    delete contentCache[name];
    LP.toast('已删除');
    await load();
  }

  async function uploadFile(file) {
    var fd = new FormData();
    fd.append('file', file);
    var res = await LP.request('/api/scripts/upload', {
      method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: fd,
    });
    if (!res.ok) { LP.toast((await res.json().catch(function () { return {}; })).error || '上传失败', 'err'); return; }
    LP.toast('已上传 ' + file.name);
    await load();
  }

  async function load() {
    var ac = new AbortController();
    var timer = setTimeout(function () { ac.abort(); }, 8000);
    try {
      var res = await LP.request('/api/scripts', { signal: ac.signal });
      var data = await res.json();
      state.scripts = data.scripts || [];
      state.total = data.total || 0;
      state.maxTotal = data.max_total || 0;
      renderList();
      renderTotal();
      var el = document.getElementById('scr-updated');
      el.textContent = '更新于 ' + new Date().toLocaleTimeString('zh-CN', { hour12: false });
      el.classList.remove('stale');
    } catch (e) { /* 保留旧快照 */ } finally { clearTimeout(timer); }
  }

  // 编辑打开时懒加载全文（列表接口不回内容，避免大脚本拖慢列表）。
  document.getElementById('scr-list').addEventListener('click', async function (e) {
    var btn = e.target.closest('[data-act]');
    if (!btn) return;
    var item = btn.closest('[data-name]');
    var name = item ? item.dataset.name : '';
    var act = btn.dataset.act;
    if (act === 'download') { downloadScript(name); return; }
    if (act === 'del') { deleteScript(name); return; }
    if (act === 'edit') {
      var hit = state.scripts.filter(function (s) { return s.name === name; })[0];
      openEditor(hit || { name: name, lang: 'text' });
      var content = await fetchContent(name);
      document.querySelector('#ed-form [name=content]').value = content;
      updateCount();
    }
  });

  document.getElementById('btn-new').addEventListener('click', function () { openEditor(null); });
  document.getElementById('ed-close').addEventListener('click', closeEditor);
  document.getElementById('ed-bd').addEventListener('click', closeEditor);
  document.getElementById('ed-form').addEventListener('submit', saveScript);
  document.querySelector('#ed-form [name=content]').addEventListener('keydown', function (e) {
    if (e.key === 'Tab') { editorTab(e); return; }
    if ((e.ctrlKey || e.metaKey) && e.key === 's') { e.preventDefault(); document.getElementById('ed-form').requestSubmit(); }
  });
  document.querySelector('#ed-form [name=content]').addEventListener('input', updateCount);
  document.getElementById('ed-download').addEventListener('click', function () {
    var name = document.querySelector('#ed-form [name=name]').value.trim();
    if (name) downloadScript(name);
  });
  document.getElementById('btn-upload').addEventListener('click', function () {
    document.getElementById('file-input').click();
  });
  document.getElementById('file-input').addEventListener('change', function (e) {
    if (e.target.files && e.target.files[0]) uploadFile(e.target.files[0]);
    e.target.value = '';
  });

  load();
  setInterval(load, 8000);
  window.addEventListener('pageshow', function (e) { if (e.persisted) load(); });
  window.addEventListener('focus', load);
})();
