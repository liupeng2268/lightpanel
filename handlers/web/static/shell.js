(() => {
  'use strict';
  const storage = { remove(key) { try { localStorage.removeItem(key); } catch {} }, get(key) { try { return localStorage.getItem(key); } catch { return null; } }, set(key,value) { try { localStorage.setItem(key,value); } catch {} } };

  // 百分比统一两位小数，与模板 pct 函数同口径（见 handlers/percent.go）。
  // 计数型指标（PIDs、进程数）不进 PERCENT_KEYS，否则会把「92 个」显示成「92.00 个」。
  const fixed = value => Number(value).toFixed(2);
  const PERCENT_KEYS = new Set(['cpu', 'mem', 'disk']);
  function formatBytes(n) {
    if (!n || n < 0) return '0 B';
    const units = ['B','KB','MB','GB','TB']; let value = n, index = 0;
    while (value >= 1024 && index < units.length - 1) { value /= 1024; index++; }
    return value.toFixed(1) + ' ' + units[index];
  }

  // refreshContainer 把 /api/overview 或 /api/system 下发的 container 对象写进 DOM。
  // 放在 shell.js 是因为首页和系统监控页都要用它：两处各写一份赋值逻辑，
  // 字段名（mem_split_note / disk_note_text …）迟早漂移成两套。
  // 展示文案仍由 Go 侧生成，这里只赋值。
  function refreshContainer(ctr) {
    if (!ctr || !ctr.detected) return;
    document.querySelectorAll('[data-ctr-metric]').forEach(el => {
      const key = el.dataset.ctrMetric, value = ctr[key];
      if (typeof value !== 'number' || value < 0) return;
      el.textContent = key.endsWith('_percent') ? fixed(value) : value;
    });
    document.querySelectorAll('[data-ctr-meter]').forEach(el => {
      const value = ctr[el.dataset.ctrMeter];
      if (typeof value === 'number' && value >= 0) el.style.width = Math.max(0, Math.min(100, value)) + '%';
    });
    // 文案为空即隐藏节点：mem_split 在 cgroup 未提供 memory.stat 时就是空串，
    // 留着空 div 会凭 line-height 撑出 2px 空隙。
    const put = (key, text) => { document.querySelectorAll('[data-ctr-text=' + key + ']').forEach(el => { el.textContent = text || ''; el.hidden = !text; }); };
    put('mem_pair', formatBytes(ctr.mem_used_bytes) + ' / ' + (ctr.mem_limit_bytes > 0 ? formatBytes(ctr.mem_limit_bytes) : '不限'));
    // 内存构成文案由 Go 侧生成（mem_split_note），前端只赋值，避免两处措辞漂移。
    if (ctr.mem_split_note) put('mem_split', ctr.mem_split_note);
    put('cores', '配额 ' + (ctr.cpu_limit_cores > 0 ? ctr.cpu_limit_cores.toFixed(2) + ' 核' : '不限'));
    put('pids_limit', '上限 ' + (ctr.pids_limit > 0 ? ctr.pids_limit : '不限'));
    put('pressure_note', ctr.pressure_some_percent >= 0 ? ('full ' + fixed(Math.max(0, ctr.pressure_full_percent || 0)) + '% · OOM ' + (ctr.oom_kill_count || 0) + ' 次') : '内核未提供 PSI');
    put('disk_note', ctr.disk_note_text || ('面板数据 ' + formatBytes(ctr.disk_data_bytes || 0)));
    put('meta', '容器 ' + ctr.id + (ctr.os ? ' · ' + ctr.os : '') + ' · 峰值 ' + formatBytes(ctr.mem_peak_bytes) + ' · Swap ' + formatBytes(ctr.swap_used_bytes) + ' / ' + (ctr.swap_limit_bytes > 0 ? formatBytes(ctr.swap_limit_bytes) : '不限') + '（峰值 ' + formatBytes(ctr.swap_peak_bytes) + '）' + (ctr.source_note ? ' · ' + ctr.source_note : '') + ' ·〈主机〉视图的 CPU/内存/磁盘为宿主机数据');
  }

  window.LP = {
    csrf() { const match = document.cookie.match(/(?:^|; )lp_csrf=([^;]*)/); return match ? decodeURIComponent(match[1]) : ''; },
    async request(url, options = {}) {
      const headers = new Headers(options.headers);
      if (options.method && options.method.toUpperCase() !== 'GET') headers.set('X-CSRF-Token', LP.csrf());
      const response = await fetch(url, {...options, headers, signal: options.signal || AbortSignal.timeout(90000)});
      if (response.redirected && new URL(response.url).pathname === '/login') throw new Error('登录已过期，请重新登录');
      if (!response.ok) throw new Error((await response.text()).trim().slice(0,160) || '请求失败，请重试');
      return response;
    },
    fixed, formatBytes, PERCENT_KEYS, refreshContainer,
    // 进程表的「关闭」按钮是 POST 表单，CSRF token 由下面的 DOMContentLoaded 注入。
    // 局部刷新重建表格后必须重新注入，否则新行点「关闭」会被 CSRF 校验拒绝。
    injectCSRF(root = document) {
      root.querySelectorAll('form').forEach(form => {
        if (form.method.toLowerCase() !== 'post' || form.action.includes('/login/auth')) return;
        let input = form.querySelector('[name=csrf_token]');
        if (!input) { input = document.createElement('input'); input.type='hidden'; input.name='csrf_token'; form.append(input); }
        input.value = LP.csrf();
      });
    },
    confirm(message) {
      return new Promise(resolve => {
        const dialog=document.createElement('dialog'); dialog.className='drawer'; dialog.setAttribute('aria-label','确认操作');
        const heading=document.createElement('h2');heading.textContent='确认操作';heading.style.marginBottom='14px';
        const text=document.createElement('p');text.textContent=message;text.className='drawer-description';
        const actions=document.createElement('div');actions.className='heading-actions';
        const cancel=document.createElement('button');cancel.className='btn btn-ghost';cancel.textContent='取消';
        const accept=document.createElement('button');accept.className='btn btn-primary';accept.textContent='确认执行';
        const finish=value=>{dialog.close();dialog.remove();resolve(value);};
        cancel.addEventListener('click',()=>finish(false));accept.addEventListener('click',()=>finish(true));
        dialog.addEventListener('cancel',e=>{e.preventDefault();finish(false);});
        actions.append(cancel,accept);dialog.append(heading,text,actions);document.body.append(dialog);dialog.showModal();cancel.focus();
      });
    },
    toast(message, error = false) {
      document.getElementById('lpToast')?.remove();
      const toast = document.createElement('div');
      toast.id = 'lpToast'; toast.className = 'toast' + (error ? ' error' : '');
      toast.setAttribute('role', error ? 'alert' : 'status'); toast.textContent = message;
      document.body.append(toast); setTimeout(() => toast.remove(), error ? 9000 : 4500);
    }, storage
  };
  const savedTheme = storage.get('lp_theme');
  const systemTheme = window.matchMedia('(prefers-color-scheme: dark)');
  document.documentElement.dataset.theme = savedTheme || (systemTheme.matches ? 'dark' : 'light');
  systemTheme.addEventListener('change', e => { if (!storage.get('lp_theme')) document.documentElement.dataset.theme = e.matches ? 'dark' : 'light'; });
  window.toggleEditForm = i => { const f = document.getElementById('edit-'+i); if(f) f.style.display = f.style.display === 'none' ? 'grid' : 'none'; };
  document.addEventListener('DOMContentLoaded', () => {
    LP.injectCSRF();
    document.querySelectorAll('input:not([type=hidden]),select,textarea').forEach(input => {
      if (!input.labels?.length && !input.hasAttribute('aria-label')) input.setAttribute('aria-label', input.placeholder || input.name || '输入');
    });
    const sidebar = document.getElementById('sidebar'), toggle = document.getElementById('toggleBtn');
    const narrow = window.matchMedia('(max-width:760px)');
    const shade = document.createElement('button'); shade.className='sidebar-shade'; shade.ariaLabel='关闭导航'; document.body.append(shade);
    const close = () => { sidebar?.classList.remove('mobile-open'); shade.classList.remove('visible'); toggle?.setAttribute('aria-expanded','false'); };
    const setNavigation = () => { close(); sidebar?.classList.toggle('collapsed', !narrow.matches && storage.get('lp_sidebar') === 'collapsed'); toggle?.setAttribute('aria-expanded',String(!narrow.matches && !sidebar?.classList.contains('collapsed'))); };
    setNavigation(); narrow.addEventListener('change',setNavigation);
    toggle?.addEventListener('click', () => {
      if (narrow.matches) { const open = sidebar.classList.toggle('mobile-open'); shade.classList.toggle('visible',open); toggle.setAttribute('aria-expanded',String(open)); }
      else { sidebar.classList.toggle('collapsed'); storage.set('lp_sidebar',sidebar.classList.contains('collapsed')?'collapsed':'expanded'); toggle.setAttribute('aria-expanded',String(!sidebar.classList.contains('collapsed'))); }
    });
    shade.addEventListener('click',close);
    document.addEventListener('keydown',e => { if(e.key==='Escape') close(); });
    document.getElementById('themeBtn')?.addEventListener('click',e => { e.preventDefault(); const theme=document.documentElement.dataset.theme==='dark'?'light':'dark'; document.documentElement.dataset.theme=theme; storage.set('lp_theme',theme); });
  });
})();
