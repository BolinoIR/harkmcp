// Webview side of the Hark chat. No dependencies.
(function () {
  const vscode = acquireVsCodeApi();
  const log = document.getElementById('log');
  const input = document.getElementById('input');
  const send = document.getElementById('send');
  const history = document.getElementById('history');
  const dot = document.getElementById('dot');
  const state = document.getElementById('state');
  const nodes = new Map();
  let readonly = false;

  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  // Small, safe markdown: code blocks, inline code, bold, italic, links, headings, lists.
  function md(src) {
    const blocks = [];
    let s = String(src ?? '').replace(/```(\w*)\n?([\s\S]*?)```/g, (_, lang, code) => {
      blocks.push(`<pre><code>${esc(code.replace(/\n$/, ''))}</code></pre>`);
      return `\u0000${blocks.length - 1}\u0000`;
    });
    s = esc(s)
      .replace(/`([^`\n]+)`/g, '<code>$1</code>')
      .replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
      .replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>')
      .replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, '<a href="$2">$1</a>')
      .replace(/(^|\s)(https?:\/\/[^\s<]+)/g, '$1<a href="$2">$2</a>')
      .replace(/^### (.*)$/gm, '<h4>$1</h4>').replace(/^## (.*)$/gm, '<h3>$1</h3>').replace(/^# (.*)$/gm, '<h3>$1</h3>')
      .replace(/^(?:[-*] .*(?:\n|$))+/gm, m => '<ul>' + m.trim().split('\n').map(l => `<li>${l.slice(2)}</li>`).join('') + '</ul>')
      .replace(/\n/g, '<br>');
    return s.replace(/\u0000(\d+)\u0000/g, (_, i) => blocks[+i]);
  }

  const time = t => { try { return new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }); } catch { return ''; } };

  function render(e) {
    const el = document.createElement('div');
    el.dataset.id = e.id;
    if (e.role === 'hark' || e.role === 'user') {
      el.className = `msg ${e.role} ${e.kind || ''}`;
      el.innerHTML = `<div class="who">${e.role === 'hark' ? 'Hark' : 'You'} <span class="time">${time(e.t)}</span></div><div class="body">${md(e.text)}</div>`;
    } else if (e.role === 'command') {
      const st = e.status === 'running' ? '<span class="badge run">running</span>'
        : e.status === 'timeout' ? '<span class="badge warn">timed out</span>'
        : e.status === 'error' ? '<span class="badge err">error</span>'
        : e.exit_code === 0 ? '<span class="badge ok">exit 0</span>' : `<span class="badge err">exit ${esc(e.exit_code)}</span>`;
      const out = (e.output || '').trim();
      el.className = 'cmd';
      el.innerHTML = `<details ${out && out.length < 600 ? 'open' : ''}><summary><span class="prompt">$</span><code>${esc(e.text)}</code>${st}</summary>
        <div class="meta">${esc(e.cwd || '')}${e.seconds != null ? ` · ${esc(e.seconds)}s` : ''} · ${e.where === 'vscode' ? 'in terminal' : 'headless'} · ${time(e.t)}</div>
        ${out ? `<pre>${esc(out.slice(-8000))}</pre>` : ''}</details>`;
    } else {
      el.className = `activity ${e.ok === false ? 'bad' : ''}`;
      el.innerHTML = `<span>${e.role === 'system' ? 'ⓘ' : '•'}</span> ${md(e.text)} <span class="time">${time(e.t)}</span>`;
    }
    return el;
  }

  function upsert(e) {
    const empty = log.querySelector('.empty');
    if (empty) empty.remove();
    const el = render(e);
    const old = nodes.get(e.id);
    if (old) old.replaceWith(el); else log.appendChild(el);
    nodes.set(e.id, el);
  }

  function nearBottom() { return log.scrollHeight - log.scrollTop - log.clientHeight < 80; }

  function all(events, ro) {
    nodes.clear();
    log.innerHTML = events.length ? '' : '<div class="empty">No messages yet. Once Hark is connected, its messages and commands appear here.</div>';
    events.forEach(upsert);
    readonly = !!ro;
    input.disabled = send.disabled = readonly;
    input.placeholder = readonly ? 'An earlier conversation (read only). Pick "Current chat" to reply.' : 'Reply to Hark… (Enter to send, Shift+Enter for a new line)';
    log.scrollTop = log.scrollHeight;
  }

  function doSend() {
    const text = input.value.trim();
    if (!text || readonly) return;
    vscode.postMessage({ type: 'send', text });
    input.value = '';
  }

  send.addEventListener('click', doSend);
  input.addEventListener('keydown', ev => {
    if (ev.key === 'Enter' && !ev.shiftKey) { ev.preventDefault(); doSend(); }
  });
  document.getElementById('copy').addEventListener('click', () => vscode.postMessage({ type: 'copy' }));
  history.addEventListener('change', () => vscode.postMessage({ type: 'open', name: history.value }));
  log.addEventListener('click', ev => {
    const a = ev.target.closest('a');
    if (a) { ev.preventDefault(); vscode.postMessage({ type: 'openLink', url: a.href }); }
  });

  window.addEventListener('message', ({ data: m }) => {
    switch (m.type) {
      case 'all': all(m.events, m.readonly); break;
      case 'events': {
        const stick = nearBottom();
        m.events.forEach(upsert);
        if (stick) log.scrollTop = log.scrollHeight;
        break;
      }
      case 'status':
        dot.className = 'dot ' + (m.connected ? 'on' : m.running ? 'wait' : 'off');
        state.textContent = m.connected ? (m.url ? 'Online' : 'Online (local only)') : m.running ? 'Starting…' : 'Server stopped';
        state.title = m.url || '';
        break;
      case 'history':
        history.innerHTML = '<option value="current">Current chat</option>' +
          m.items.map(i => `<option value="${esc(i.name)}">${esc(i.name.replace('.jsonl', '').replace('T', ' '))} · ${esc(i.preview.slice(0, 40))}</option>`).join('');
        break;
      case 'error': {
        const el = document.createElement('div');
        el.className = 'activity bad';
        el.textContent = m.text;
        log.appendChild(el);
        break;
      }
    }
  });

  vscode.postMessage({ type: 'ready' });
})();
