// 终端页：xterm.js 接 /terminal/ws。
// 建连时序很关键：必须先用 fit() 量出真实 rows/cols，再把尺寸放进 query 建 WebSocket。
// 后端用 pty.StartWithSize 按该尺寸启动 shell，shell 第一次打印提示符就按正确宽度排版。
// 反之（先按猜测尺寸启动、再靠 resize 纠正）会在窄屏上让提示符折行且重绘残留，
// 表现为「提示符显示两遍」——这是手机/窄容器专有的问题，宽屏上看不出来。
// PTY 输出走二进制帧（可能含非法 UTF-8），错误走 \x00err\x00 前缀的文本帧。
(() => {
 'use strict';
 const host = document.getElementById('terminal-host');
 const statusEl = document.querySelector('[data-terminal-status]');
 const setStatus = text => { if (statusEl) statusEl.textContent = text; };

 // 组件缺失就早退：xterm CDN 加载失败或模板改动都会走到这里
 if (!host || typeof window.Terminal !== 'function') {
  setStatus('终端组件未就绪');
  return;
 }

 // 主题背景与 .terminal-host 同色（#1a1b26），让画布与容器底色一致：
 // xterm 默认背景是纯黑 #000，与外框会在底部形成一条色差带（看起来像多了一行）。
 const term = new window.Terminal({
  cursorBlink: true,
  fontFamily: 'monospace',
  fontSize: 13,
  theme: {
   background: '#1a1b26',
   foreground: '#e7eaf0',
   cursor: '#e7eaf0',
   selectionBackground: '#33467c',
  },
 });
 const fit = new window.FitAddon.FitAddon();
 term.loadAddon(fit);
 term.open(host);
 fit.fit(); // 先测一次拿到初始值，字体就绪后建连前会再测一次

 let ws = null;
 let lastRows = 0;
 let lastCols = 0;

 // 建连 URL 带上真实尺寸。rows/cols 为 0 时后端会回退到保守默认值（24x80）。
 function buildURL() {
  const wsProto = location.protocol === 'https:' ? 'wss://' : 'ws://';
  const r = term.rows > 0 ? term.rows : 0;
  const c = term.cols > 0 ? term.cols : 0;
  return wsProto + location.host + '/terminal/ws?rows=' + r + '&cols=' + c;
 }

 // 发送窗口尺寸；只有 rows/cols 确实变化时才发，避免无意义的 TIOCSWINSZ + SIGWINCH 重绘。
 function sendResize() {
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  if (term.rows === lastRows && term.cols === lastCols) return;
  lastRows = term.rows;
  lastCols = term.cols;
  ws.send(JSON.stringify({ type: 'resize', rows: term.rows, cols: term.cols }));
 }

 // 重新测量并同步尺寸。
 // 字体未就绪时 fit() 按回退字体估字符宽度，cols 会偏大：PTY 按偏大的列数排版，
 // 而 xterm 实际渲染宽度更窄，光标就会落在与可见文本不一致的列上（表现为
 // 光标停在提示符中间/井号前一格）。所以字体就绪后必须再 fit 一次。
 function refit() {
  fit.fit();
  sendResize();
 }

 function connect() {
  if (ws) return; // 只连一次：超时兜底与 fonts.ready 可能都触发
  ws = new WebSocket(buildURL());
  ws.binaryType = 'arraybuffer';

  ws.onopen = () => { setStatus('已连接'); sendResize(); };
  // 多会话下连接被拒绝，最可能是并发会话数已达上限（详见后端 terminalMaxSessions）。
  // 注意：WS 握手失败时浏览器拿不到 HTTP 409 状态码，只能笼统触发 error/close，
  // 所以文案要同时点明「会话上限」与「网络」两种可能，别再只写「已断开」让人误判。
  ws.onclose = () => setStatus('连接已关闭 · 若会话已满（最多 5 个），请关闭其他终端页后刷新');
  ws.onerror = () => setStatus('连接失败 · 请检查网络，或关闭其他终端页（最多 5 个会话）后重试');
  ws.onmessage = onMessage;
 }

 function onMessage(ev) {
  if (typeof ev.data === 'string') {
   // 文本帧只有错误控制消息，前缀 \x00err\x00 后跟原因
   if (ev.data.charCodeAt(0) === 0 && ev.data.slice(1, 4) === 'err' && ev.data.charCodeAt(4) === 0) {
    setStatus(ev.data.slice(5));
   } else {
    term.write(ev.data);
   }
   return;
  }
  // 二进制帧：PTY 原始输出，xterm 接受 Uint8Array
  if (ev.data instanceof ArrayBuffer) term.write(new Uint8Array(ev.data));
  else term.write(ev.data);
 }

 // 用户键入：连接可用才发，避免 closed 后静默丢数据
 term.onData(data => { if (ws && ws.readyState === WebSocket.OPEN) ws.send(data); });

 // 浏览器窗口变化：重算尺寸后把新 rows/cols 同步给 PTY（旋屏、地址栏收放、软键盘）
 window.addEventListener('resize', () => { refit(); });

 // 等字体就绪再建连，保证本次测得的 cols 是真实字体下的宽度。
 // 兜底超时：字体事件异常时不至于永远不连接。
 const fontsReady = (document.fonts && document.fonts.ready)
  ? Promise.resolve(document.fonts.ready).catch(() => {})
  : Promise.resolve();
 const timeout = new Promise(resolve => setTimeout(resolve, 1500));
 Promise.race([fontsReady, timeout]).then(() => {
  fit.fit();
  // 让布局稳定后再建连，避免刚 fit 完尺寸又变
  requestAnimationFrame(() => { fit.fit(); connect(); });
 });

 // ---------- 剪贴板 ----------
 // 背景：xterm 默认只给 Ctrl+Shift+C / Ctrl+Shift+V，而 Ctrl+C 是 SIGINT（中断命令），
 // 所以用户会觉得"终端不能复制粘贴"。这里补主流终端的交互：
 //   Ctrl+C 有选区 → 复制；无选区 → 保持中断语义
 //   Ctrl+V / Ctrl+Shift+V → 粘贴
 //   右键 → 有选区复制、无选区粘贴（触屏设备除外，见下）
 const isCoarsePointer = window.matchMedia && window.matchMedia('(pointer: coarse)').matches;

 // navigator.clipboard 只在安全上下文（https / localhost）可用；
 // 其余情形（如 http 直连内网 IP）回落到 execCommand。
 function copySelection() {
  const text = term.getSelection();
  if (!text) return false;
  if (navigator.clipboard && window.isSecureContext) {
   navigator.clipboard.writeText(text).then(
    () => setStatus('已复制 ' + text.length + ' 字符'),
    err => setStatus('复制失败：' + (err && err.message ? err.message : '浏览器拒绝'))
   );
   return true;
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.top = '-1000px';
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
  document.body.removeChild(ta);
  setStatus(ok ? '已复制 ' + text.length + ' 字符' : '复制失败：浏览器拒绝');
  return ok;
 }

 // 粘贴走 term.paste 而不是直接 ws.send：shell 开启 bracketed-paste 时
 // xterm 会包上 \x1b[200~，多行内容不会逐行立即执行，避免误触危险命令。
 function pasteFromClipboard() {
  if (!(navigator.clipboard && navigator.clipboard.readText)) {
   setStatus('浏览器不允许读取剪贴板，请用 Ctrl+Shift+V');
   return;
  }
  navigator.clipboard.readText().then(text => {
   if (!text) return;
   term.paste(text);
   setStatus('已粘贴 ' + text.length + ' 字符');
  }).catch(err => {
   setStatus('粘贴被拒绝：' + (err && err.message ? err.message : '需要授予剪贴板权限') + '（可改用 Ctrl+Shift+V）');
  });
 }

 // attachCustomKeyEventHandler 返回 false = 不由 xterm 处理该事件。
 // 注意必须同时 preventDefault，否则 Ctrl+V 会再走一次浏览器原生粘贴造成重复。
 term.attachCustomKeyEventHandler(ev => {
  if (ev.type !== 'keydown') return true;
  const pureCtrl = ev.ctrlKey && !ev.altKey && !ev.metaKey && !ev.shiftKey;
  if (pureCtrl && (ev.code === 'KeyC' || ev.key === 'c' || ev.key === 'C')) {
   if (term.hasSelection()) {
    ev.preventDefault();
    copySelection();
    return false;
   }
   return true; // 无选区：交给终端发 \x03（SIGINT）
  }
  if (pureCtrl && (ev.code === 'KeyV' || ev.key === 'v' || ev.key === 'V')) {
   ev.preventDefault();
   pasteFromClipboard();
   return false;
  }
  return true;
 });

 // 右键菜单：桌面端接管，触屏设备不接管（长按通常是想选词，
 // 抢了 contextmenu 反而会让系统菜单消失、无法选中复制）。
 if (!isCoarsePointer) {
  host.addEventListener('contextmenu', ev => {
   ev.preventDefault();
   if (term.hasSelection()) copySelection();
   else pasteFromClipboard();
  });
 }
})();
