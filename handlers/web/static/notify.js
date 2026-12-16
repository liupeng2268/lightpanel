/* 通知渠道页（T2）：渠道卡片、类型驱动的动态表单、发送测试、发送记录。
   配置项按渠道类型渲染（钉钉/企微/TG/Bark 各不同），保存后立即回列表。 */
(function () {
  'use strict';
  var LP = window.LP;
  var csrf = LP.csrf();

  var state = { channels: [], types: [], logs: [], editingId: null };

  // 渠道类型的配置项说明（placeholder 与提示文案，按类型给出）
  var FIELD_DEFS = {
    dingtalk: {
      label: 'Webhook 地址', key: 'webhook', placeholder: 'https://oapi.dingtalk.com/robot/send?access_token=…',
      hint: '群设置 → 机器人 → 添加机器人 → 自定义，把 Webhook 地址粘进来',
    },
    wecom: {
      label: 'Webhook 地址', key: 'webhook', placeholder: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…',
      hint: '群聊 → 添加群机器人 → 把 Webhook 地址粘进来',
    },
    telegram: {
      label: 'Bot Token', key: 'token', placeholder: '123456:AA…（@BotFather 创建）',
      hint: '',
    },
    bark: {
      label: '设备 Key（或完整 URL）', key: 'device', placeholder: '如 xxxxxxx 或 https://api.day.app/xxxxxxx',
      hint: '',
    },
  };
  var TG_CHAT_HINT = { label: 'Chat ID', key: 'chat_id', placeholder: '如 123456789（@userinfobot 查询）', hint: '' };
  var BARK_GROUP_HINT = { label: '分组（可选）', key: 'group', placeholder: '朱雀面板', hint: '' };

  function typeKeys(t) {
    if (t === 'telegram') return ['token', 'chat_id'];
    if (t === 'bark') return ['device', 'group'];
    return ['webhook'];
  }

  function fieldDef(t, key) {
    if (key === 'chat_id') return TG_CHAT_HINT;
    if (key === 'group') return BARK_GROUP_HINT;
    return FIELD_DEFS[t][key] || { label: key, key: key, placeholder: '', hint: '' };
  }

  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }

  function renderChannels() {
    var box = document.getElementById('channel-list');
    if (!state.channels.length) {
      box.innerHTML = '<div class="nc-banner info" style="display:flex"><i class="fa-solid fa-circle-info"></i><div>还没有渠道。点右上角「新建渠道」添加第一个（钉钉 / 企微 / Telegram / Bark）。</div></div>';
      return;
    }
    box.innerHTML = state.channels.map(function (c) {
      var badge = c.enabled
        ? '<span class="nc-badge ok">已启用</span>'
        : '<span class="nc-badge muted">已停用</span>';
      var conf = c.configured
        ? '<span class="nc-badge ok">配置齐全</span>'
        : '<span class="nc-badge bad">配置不全</span>';
      return '<div class="nc-item card" data-id="' + esc(c.id) + '">' +
        '<div class="nc-main">' +
          '<div class="nc-name">' + esc(c.name) + ' <span class="nc-type">' + esc(typeLabel(c.type)) + '</span></div>' +
          '<div class="nc-meta">' + badge + conf + '<span>' + esc(c.created_at ? fmtTime(c.created_at) : '') + '</span></div>' +
        '</div>' +
        '<div class="nc-actions">' +
          '<button class="icon-btn" data-act="edit" title="编辑"><i class="fa-solid fa-pen"></i></button>' +
          '<button class="icon-btn" data-act="test" title="发送测试消息"><i class="fa-solid fa-paper-plane"></i></button>' +
          '<button class="icon-btn danger" data-act="del" title="删除"><i class="fa-solid fa-trash"></i></button>' +
        '</div>' +
      '</div>';
    }).join('');
  }

  function typeLabel(t) {
    var hit = state.types.filter(function (x) { return x.type === t; })[0];
    return hit ? hit.name : t;
  }

  function fmtTime(unix) {
    if (!unix) return '—';
    var d = new Date(unix * 1000);
    var p = function (n) { return (n < 10 ? '0' : '') + n; };
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }

  function renderLogs() {
    var box = document.getElementById('log-list');
    if (!state.logs.length) {
      box.innerHTML = '<div class="nc-log" style="color:var(--text2)">暂无发送记录</div>';
      return;
    }
    box.innerHTML = state.logs.slice().reverse().map(function (l) {
      return '<div class="nc-log">' +
        '<span class="' + (l.ok ? 'ok' : 'bad') + '">' + (l.ok ? '✓' : '✗') + '</span>' +
        '<span class="nc-log-title" title="' + esc(l.title) + '">' + esc(l.channel) + ' · ' + esc(l.title) + '</span>' +
        '<span>' + esc(fmtTime(l.at)) + '</span>' +
        (l.err ? '<span class="bad" title="' + esc(l.err) + '">' + esc(shorten(l.err, 40)) + '</span>' : '') +
      '</div>';
    }).join('');
  }

  function shorten(s, n) {
    s = String(s || '');
    return s.length > n ? s.slice(0, n) + '…' : s;
  }

  function renderTypeOptions() {
    var sel = document.getElementById('ch-type');
    sel.innerHTML = state.types.map(function (t) {
      return '<option value="' + esc(t.type) + '">' + esc(t.name) + '</option>';
    }).join('');
  }

  function renderFields() {
    var type = document.querySelector('#ch-form [name=type]').value;
    var box = document.getElementById('ch-fields');
    box.innerHTML = typeKeys(type).map(function (key) {
      var d = fieldDef(type, key);
      return '<div class="nc-drawer-field">' +
        '<label>' + esc(d.label) + '</label>' +
        '<input class="input" name="cfg_' + key + '" placeholder="' + esc(d.placeholder) + '">' +
        (d.hint ? '<div class="hint">' + esc(d.hint) + '</div>' : '') +
      '</div>';
    }).join('');
  }

  function openDrawer(ch) {
    state.editingId = ch ? ch.id : null;
    document.getElementById('ch-drawer-title').textContent = ch ? '编辑渠道' : '新建渠道';
    var form = document.getElementById('ch-form');
    form.reset();
    form.querySelector('[name=id]').value = ch ? ch.id : '';
    form.querySelector('[name=type]').value = ch ? ch.type : (state.types[0] ? state.types[0].type : '');
    form.querySelector('[name=name]').value = ch ? ch.name : '';
    form.querySelector('[name=enabled]').checked = ch ? ch.enabled : true;
    renderFields();
    document.getElementById('ch-drawer').classList.add('open');
    document.getElementById('ch-drawer-bd').classList.add('open');
  }

  function closeDrawer() {
    document.getElementById('ch-drawer').classList.remove('open');
    document.getElementById('ch-drawer-bd').classList.remove('open');
  }

  function collectForm() {
    var form = document.getElementById('ch-form');
    var fd = new FormData(form);
    var out = { id: fd.get('id'), type: fd.get('type'), name: fd.get('name'), enabled: fd.get('enabled') === 'on' ? 'on' : '' };
    state.types.forEach(function (t) {
      if (t.type === out.type) t.keys.forEach(function (k) { out['cfg_' + k] = fd.get('cfg_' + k) || ''; });
    });
    return out;
  }

  async function saveChannel() {
    var data = collectForm();
    if (!data.name.trim()) { LP.toast('请填写显示名称', 'err'); return; }
    var res = await LP.request('/api/notify/channels', {
      method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: new URLSearchParams(data),
    });
    if (!res.ok) { LP.toast((await res.json()).error || '保存失败', 'err'); return; }
    LP.toast('已保存');
    closeDrawer();
    await load();
  }

  async function testChannel(id) {
    var res = await LP.request('/api/notify/test', {
      method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: new URLSearchParams({ id: id }),
    });
    var data = await res.json().catch(function () { return {}; });
    if (res.ok) LP.toast('测试消息已发送，去手机上看看');
    else LP.toast(data.error || '发送失败', 'err');
    await load();
  }

  async function deleteChannel(id) {
    var ch = state.channels.filter(function (c) { return c.id === id; })[0];
    if (!confirm('删除渠道「' + (ch ? ch.name : id) + '」？删除后任务告警不再走这个渠道。')) return;
    var res = await LP.request('/api/notify/delete', {
      method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: new URLSearchParams({ id: id }),
    });
    if (!res.ok) { LP.toast((await res.json()).error || '删除失败', 'err'); return; }
    LP.toast('已删除');
    await load();
  }

  async function load() {
    var ac = new AbortController();
    var timer = setTimeout(function () { ac.abort(); }, 8000);
    try {
      var res = await LP.request('/api/notify/channels', { signal: ac.signal });
      var data = await res.json();
      state.channels = data.channels || [];
      state.types = data.types || [];
      state.logs = data.logs || [];
      renderTypeOptions();
      renderChannels();
      renderLogs();
      document.getElementById('key-banner').style.display = data.key_ready === false ? 'flex' : 'none';
      var el = document.getElementById('notify-updated');
      el.textContent = '更新于 ' + new Date().toLocaleTimeString('zh-CN', { hour12: false });
      el.classList.remove('stale');
    } catch (e) { /* 超时或断网：保留旧快照 */ } finally { clearTimeout(timer); }
  }

  document.getElementById('btn-add-channel').addEventListener('click', function () { openDrawer(null); });
  document.getElementById('ch-drawer-close').addEventListener('click', closeDrawer);
  document.getElementById('ch-drawer-bd').addEventListener('click', closeDrawer);
  document.querySelector('#ch-form [name=type]').addEventListener('change', renderFields);
  document.getElementById('ch-form').addEventListener('submit', function (e) { e.preventDefault(); saveChannel(); });
  document.getElementById('ch-test-btn').addEventListener('click', function () {
    var id = document.querySelector('#ch-form [name=id]').value;
    if (id) testChannel(id);
  });
  document.getElementById('channel-list').addEventListener('click', function (e) {
    var btn = e.target.closest('[data-act]');
    if (!btn) return;
    var item = btn.closest('[data-id]');
    var id = item ? item.dataset.id : '';
    var act = btn.dataset.act;
    if (act === 'edit') openDrawer(state.channels.filter(function (c) { return c.id === id; })[0]);
    if (act === 'test') testChannel(id);
    if (act === 'del') deleteChannel(id);
  });

  load();
  setInterval(load, 8000);
  window.addEventListener('pageshow', function (e) { if (e.persisted) load(); });
  window.addEventListener('focus', load);
})();
