// 终端页：xterm.js 接 /terminal/ws。
// 后端 PTY 初始窗口是 0x0，依赖 onopen 后立刻发一次 resize 才有正常尺寸；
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

 const term = new window.Terminal({ cursorBlink: true, fontFamily: 'monospace', fontSize: 13 });
 const fit = new window.FitAddon.FitAddon();
 term.loadAddon(fit);
 term.open(host);
 fit.fit();

 const wsProto = location.protocol === 'https:' ? 'wss://' : 'ws://';
 const ws = new WebSocket(wsProto + location.host + '/terminal/ws');
 ws.binaryType = 'arraybuffer';

 // 发送窗口尺寸；rows/cols 只有在 fit 之后才是真实值
 function sendResize() {
  if (ws.readyState === WebSocket.OPEN) {
   ws.send(JSON.stringify({ type: 'resize', rows: term.rows, cols: term.cols }));
  }
 }

 ws.onopen = () => { setStatus('已连接'); sendResize(); };
 ws.onclose = () => setStatus('连接已断开');
 ws.onerror = () => setStatus('连接出错');

 ws.onmessage = ev => {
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
 };

 // 用户键入：连接可用才发，避免 closed 后静默丢数据
 term.onData(data => { if (ws.readyState === WebSocket.OPEN) ws.send(data); });

 // 浏览器窗口变化：重算尺寸后把新 rows/cols 同步给 PTY
 window.addEventListener('resize', () => {
  fit.fit();
  sendResize();
 });
})();
