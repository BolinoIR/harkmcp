// Hark chat webview. No dependencies.
(function () {
  const vscode = acquireVsCodeApi();
  const $ = s => document.querySelector(s);
  const log = $('#log'), input = $('#input'), sendBtn = $('#send'), statusEl = $('#status'), banners = $('#banners'), acctEl = $('#acct'), chipsEl = $('#chips'), boxEl = $('#box');
  const menu = $('#menu'), histMenu = $('#history'), waitingEl = $('#waiting'), box = $('#box');
  const lightbox = $('#lightbox'), toastEl = $('#toast'), roBar = $('#readonly');

  const I = {
    link: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M6.5 9.5l3-3"/><path d="M7 4.5l1.2-1.2a2.8 2.8 0 0 1 4 4L11 8.5M9 11.5l-1.2 1.2a2.8 2.8 0 0 1-4-4L5 7.5"/></svg>',
    folder: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"><path d="M1.75 4.25a1 1 0 0 1 1-1h3.3l1.5 1.5h5.7a1 1 0 0 1 1 1v6.5a1 1 0 0 1-1 1H2.75a1 1 0 0 1-1-1z"/></svg>',
    hark: '<svg viewBox="0 0 16 16" fill="currentColor"><rect x="3" y="2" width="2.2" height="12" rx="1.1"/><rect x="10.8" y="2" width="2.2" height="12" rx="1.1"/><rect x="3" y="7" width="10" height="2.2" rx="1.1"/></svg>',
    check: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-7"/></svg>',
    checks: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M1.5 8.5l3 3 6-7M7.5 11.5l.5.3 6-7.3"/></svg>',
    x: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M4 4l8 8M12 4l-8 8"/></svg>',
    clock: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><circle cx="8" cy="8" r="6"/><path d="M8 4.5V8l2.5 1.5"/></svg>',
    file: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round"><path d="M4 1.5h5l3.5 3.5v9.5H4z"/><path d="M9 1.5V5h3.5"/></svg>',
    bell: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"><path d="M4 11V7a4 4 0 0 1 8 0v4l1 1.5H3L4 11Z"/><path d="M6.5 14a1.6 1.6 0 0 0 3 0"/></svg>',
    bellOff: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"><path d="M4 11V7a4 4 0 0 1 8 0v4l1 1.5H3L4 11Z"/><path d="M2 2l12 12" stroke-linecap="round"/></svg>',
    spin: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M8 2a6 6 0 1 1-6 6" /></svg>',
    ban: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6"><circle cx="8" cy="8" r="6"/><path d="M3.8 12.2l8.4-8.4"/></svg>',
    dot: '<svg viewBox="0 0 16 16" fill="currentColor"><circle cx="8" cy="8" r="2.5"/></svg>',
    copy: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4"><rect x="5" y="5" width="8.5" height="8.5" rx="1.5"/><path d="M3 10.5V3.5A1 1 0 0 1 4 2.5h6.5"/></svg>',
    image: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4"><rect x="2" y="3" width="12" height="10" rx="1.5"/><circle cx="6" cy="6.5" r="1.2"/><path d="M14 11l-3.5-3.5L4 13"/></svg>',
    code: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M5.5 4.5L2 8l3.5 3.5M10.5 4.5L14 8l-3.5 3.5"/></svg>',
    warn: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round"><path d="M8 2l6.5 11.5h-13z"/><path d="M8 6.5v3M8 11.6v.1" stroke-linecap="round"/></svg>',
  };

  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  // Small, safe Markdown: fenced code, inline code, bold, italic, links, headings, lists, paragraphs.
  function md(src) {
    const blocks = [];
    let s = String(src ?? '').replace(/\r\n/g, '\n').replace(/```[\w-]*\n?([\s\S]*?)```/g, (_, code) => {
      blocks.push(`<pre><code>${esc(code.replace(/\n$/, ''))}</code></pre>`);
      return `\u0000${blocks.length - 1}\u0000`;
    });
    s = esc(s)
      .replace(/`([^`\n]+)`/g, '<code>$1</code>')
      .replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
      .replace(/(^|[^*\w])\*([^*\n]+)\*/g, '$1<em>$2</em>')
      .replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, '<a href="$2">$1</a>')
      .replace(/(^|[\s(])(https?:\/\/[^\s<)]+)/g, '$1<a href="$2">$2</a>');
    const out = [];
    let list = null;
    for (const line of s.split('\n')) {
      const li = line.match(/^\s*(?:[-*•]|\d+\.)\s+(.*)$/);
      if (li) { (list ||= []).push(`<li>${li[1]}</li>`); continue; }
      if (list) { out.push(`<ul>${list.join('')}</ul>`); list = null; }
      const h = line.match(/^(#{1,4})\s+(.*)$/);
      if (h) { out.push(`<h4>${h[2]}</h4>`); continue; }
      out.push(line);
    }
    if (list) { out.push(`<ul>${list.join('')}</ul>`); }
    const html = out.join('\n').split(/\n{2,}/).map(p => {
      const t = p.trim();
      if (!t) return '';
      if (/^(<ul>|<h4>|\u0000)/.test(t)) return t.replace(/\n/g, '');
      return `<p>${t.replace(/\n/g, '<br>')}</p>`;
    }).join('');
    return html.replace(/\u0000(\d+)\u0000/g, (_, i) => blocks[+i]);
  }

  const timeOf = t => { const d = new Date(t); return isNaN(d) ? '' : d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }); };
  const dayOf = t => {
    const d = new Date(t); if (isNaN(d)) return '';
    const today = new Date(); const y = new Date(); y.setDate(today.getDate() - 1);
    if (d.toDateString() === today.toDateString()) return 'Today';
    if (d.toDateString() === y.toDateString()) return 'Yesterday';
    return d.toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric' });
  };
  const dur = s => s == null ? '' : s < 1 ? `${Math.round(s * 1000)} ms` : s < 60 ? `${s.toFixed(1)} s` : `${Math.floor(s / 60)}m ${Math.round(s % 60)}s`;

  // ---------- state ----------
  let events = new Map();      // id -> event
  let readonly = false;
  let pending = [];  // files to send: {name, path?, data?, mime?, size, preview?}
  const MAX_PASTE = 25 * 1024 * 1024;
  let status = null, connected = false, waiting = false;
  const expanded = new Set(), collapsed = new Set(), shownActs = new Set(), media = new Map();

  function sorted() { return [...events.values()].sort((a, b) => a.seq - b.seq); }

  // ---------- rendering ----------
  function renderCommand(e) {
    const running = e.status === 'running';
    const ok = e.status === 'done' && e.exit_code === 0;
    let state, pill;
    if (running) { state = `<span class="state run">${I.spin}</span>`; pill = '<span class="pill run">running</span>'; }
    else if (e.status === 'declined') { state = `<span class="state warn">${I.ban}</span>`; pill = '<span class="pill warn">declined</span>'; }
    else if (e.status === 'timeout') { state = `<span class="state warn">${I.clock}</span>`; pill = '<span class="pill warn">timed out</span>'; }
    else if (ok) { state = `<span class="state ok">${I.check}</span>`; pill = '<span class="pill ok">exit 0</span>'; }
    else { state = `<span class="state bad">${I.x}</span>`; pill = `<span class="pill bad">${e.exit_code != null ? 'exit ' + esc(e.exit_code) : 'error'}</span>`; }
    const out = (e.output || '').replace(/\s+$/, '');
    const isCollapsed = collapsed.has(e.id) || (!running && !out && e.status !== 'error');
    const cls = ['cmd', expanded.has(e.id) ? 'expanded' : '', isCollapsed && !expanded.has(e.id) ? 'collapsed' : ''].join(' ');
    return `<div class="${cls}" data-id="${e.id}" data-kind="cmd">
      <div class="head" data-act="toggle">${state}
        <div class="line"><span class="ps">${e.shell === 'cmd' ? '&gt;' : e.shell && e.shell !== 'powershell' && e.shell !== 'bash' && e.shell !== 'sh' ? '▸' : '$'} </span>${esc(e.text)}</div>
        <div class="facts">${!running && e.seconds != null ? `<span>${dur(e.seconds)}</span>` : ''}${pill}</div>
      </div>
      <div class="out">${out ? `<pre>${esc(out)}</pre><button class="icon-btn copy" data-act="copy-out" title="Copy output">${I.copy}</button>`
        : `<pre class="none">${running ? 'Waiting for output…' : 'No output'}</pre>`}</div>
      <div class="foot"><span>${esc(e.cwd || '')}</span><span>·</span><span>${esc(e.shell || 'shell')}</span><span>·</span><span>${timeOf(e.t)}</span></div>
    </div>`;
  }

  const ACCT_COLORS = ['#7c83ff', '#34d399', '#f472b6', '#fbbf24', '#38bdf8', '#fb923c', '#a78bfa', '#2dd4bf'];
  function acctColor(a) { let h = 0; for (const c of a) h = (h * 31 + c.charCodeAt(0)) >>> 0; return ACCT_COLORS[h % ACCT_COLORS.length]; }
  function acctTag(e) {
    if (!e.account) return '';
    const short = e.account.includes('@') ? e.account.split('@')[0] : e.account;
    return `<span class="acct-tag" style="--ac:${acctColor(e.account)}" title="Hark account: ${esc(e.account)}"><i>${esc(short.charAt(0).toUpperCase())}</i>${esc(short)}</span>`;
  }

  function renderLive(e) {
    const running = e.status === 'running';
    const steps = (e.output || '').split('\n\nReply:\n');
    const list = (steps[0] || '').startsWith('Reply:\n') ? '' : steps[0];
    const reply = steps.length > 1 ? steps[1] : ((e.output || '').startsWith('Reply:\n') ? e.output.slice(7) : '');
    const open = expanded.has(e.id) || (running && !collapsed.has(e.id));
    const lines = list ? list.split('\n').filter(Boolean) : [];
    return `<div class="live ${running ? 'run' : 'done'} ${open ? 'open' : ''}" data-id="${e.id}">
      <div class="head" data-act="toggle-live"><span class="avatar">${I.hark}</span>
        <div class="line">${esc(e.text)}${running ? '<span class="dots"><i></i><i></i><i></i></span>' : ''}</div>
        <div class="facts">${acctTag(e)}${lines.length ? `<span>${lines.length} step${lines.length > 1 ? 's' : ''}</span>` : ''}${running ? '<span class="pill run">live</span>' : '<span class="pill ok">done</span>'}<time>${timeOf(e.t)}</time></div>
      </div>
      <div class="lsteps">${lines.map((l, i) => `<div class="lstep ${running && i === lines.length - 1 ? 'cur' : ''}">${running && i === lines.length - 1 ? I.spin : I.check}<span>${esc(l.replace(/^• /, ''))}</span></div>`).join('')}
        ${reply ? `<div class="reply body">${md(reply)}</div>` : ''}${!lines.length && !reply ? `<div class="lstep none">${running ? 'Waiting for Hark to start…' : 'Nothing to show'}</div>` : ''}</div>
    </div>`;
  }

  function renderAccount(snap) {
    const l = snap && snap.link;
    if (!l || !l.linked) {
      acctEl.style.display = 'flex';
      acctEl.className = 'acct off';
      acctEl.innerHTML = `<span class="grow">Send what you write here to Hark</span><button class="btn secondary" data-act="link-hark">Link Hark</button>`;
      return;
    }
    const a = (snap.accounts || []).find(x => x.active) || {};
    const bar = (m, lbl) => m ? `<span class="meter" title="${esc(lbl)}: ${m.remaining_percent}% left${m.resets_at ? ' · resets ' + esc(new Date(m.resets_at).toLocaleString()) : ''}"><span class="lbl">${lbl}</span><span class="track"><span class="fill ${m.remaining_percent < 15 ? 'low' : m.remaining_percent < 40 ? 'mid' : ''}" style="width:${m.remaining_percent}%"></span></span><b>${m.remaining_percent}%</b></span>` : '';
    acctEl.style.display = 'flex';
    acctEl.className = 'acct' + (l.enabled ? '' : ' paused') + (a.error ? ' err' : '');
    acctEl.innerHTML = `<button class="who" data-act="accounts" title="${esc(a.error || 'Hark accounts & usage')}"><span class="avatar">${I.hark}</span>
        <span class="id"><b>${esc(a.email || a.label || 'Hark account')}</b><small>${l.enabled ? '→ ' + esc(l.conversation_title || 'Main chat') : 'paused'}${a.plan ? ' · ' + esc(a.plan) : ''}${snap.accounts.length > 1 ? ' · ' + snap.accounts.length + ' accounts' : ''}</small></span></button>
      <span class="meters">${bar(a.daily, 'Today')}${bar(a.monthly, 'Month')}</span>
      <button class="icon-btn" data-act="toggle-notify" title="${l.enabled ? 'Stop sending my messages to Hark' : 'Send my messages to Hark'}">${l.enabled ? I.bell : I.bellOff}</button>`;
  }

  function renderActs(group) {
    const key = group[0].id;
    const limit = shownActs.has(key) ? group.length : 3;
    const hidden = group.length - limit;
    const items = group.slice(hidden > 0 ? hidden : 0).map(e =>
      `<div class="act ${e.ok === false ? 'bad' : ''}">${e.ok === false ? I.x : I.dot}<span class="t" title="${esc(e.text)}">${esc(e.text)}</span><time>${timeOf(e.t)}</time></div>`).join('');
    return `<div class="acts" data-id="${key}">${hidden > 0 ? `<button class="more" data-act="more-acts">${hidden} earlier action${hidden > 1 ? 's' : ''}</button>` : ''}${items}</div>`;
  }

  function render(stick) {
    const evs = sorted();
    const atBottom = log.scrollHeight - log.scrollTop - log.clientHeight < 60;
    if (!evs.length) { log.innerHTML = readonly ? '<div class="welcome"><p>This conversation is empty.</p></div>' : welcome(); return; }
    const html = [];
    let lastDay = '', acts = [], prevRole = '', prevAcct = '';
    const flush = () => { if (acts.length) { html.push(renderActs(acts)); acts = []; } };
    for (const e of evs) {
      const day = dayOf(e.t);
      if (day && day !== lastDay) { flush(); html.push(`<div class="day">${day}</div>`); lastDay = day; prevRole = ''; }
      if (e.role === 'activity' && e.tool === 'hark_live') { flush(); html.push(renderLive(e)); prevRole = 'live'; continue; }
      if (e.role === 'activity') { acts.push(e); continue; }
      flush();
      if (e.role === 'hark') {
        const label = e.kind === 'question' ? '<span class="tag">asking you</span>' : '';
        const showWho = prevRole !== 'hark' || (e.account || '') !== prevAcct;
        prevAcct = e.account || '';
        html.push(`<div class="msg hark ${esc(e.kind || '')}" data-id="${e.id}">${showWho || e.kind === 'question'
          ? `<div class="who"><span class="avatar">${I.hark}</span><b>Hark</b>${acctTag(e)}${label}<time>${timeOf(e.t)}</time></div>` : ''}<div class="body">${md(e.text)}</div></div>`);
      } else if (e.role === 'user') {
        const files = (e.files || []).map(f => {
          const img = /^image\//.test(f.mime || '') || isImg(f.name);
          if (img) { const src = media.get(f.media); if (!src) vscode.postMessage({ type: 'media', name: f.media });
            return `<img class="att-img" src="${src || ''}" alt="${esc(f.name)}" title="${esc(f.name)} · ${fmtSize(f.size)}" data-act="zoom-att">`; }
          return `<button class="att" data-act="open-file" data-media="${esc(f.media)}" data-mime="${esc(f.mime || '')}" title="${esc(f.from || f.name)}">${I.file}<span class="nm">${esc(f.name)}</span><small>${fmtSize(f.size)}</small></button>`;
        }).join('');
        html.push(`<div class="msg user" data-id="${e.id}">${files ? `<div class="atts">${files}</div>` : ''}${e.text ? `<div class="bubble body">${md(e.text)}</div>` : ''}
          <div class="meta">${acctTag(e)}${timeOf(e.t)}${e.read_by_hark ? `<span title="Hark read this">${I.checks}</span> Read` : ''}</div></div>`);
      } else if (e.role === 'command') {
        html.push(renderCommand(e));
      } else if (e.role === 'image') {
        const src = media.get(e.media);
        if (!src && e.media) vscode.postMessage({ type: 'media', name: e.media });
        html.push(`<div class="shot" data-id="${e.id}">${src ? `<img src="${src}" alt="${esc(e.text)}" data-act="zoom">` : '<img alt="">'}
          <div class="cap">${I.image}<span>${esc(e.text)}</span><span>·</span><time>${timeOf(e.t)}</time></div></div>`);
      } else if (e.kind === 'hark_form') {
        html.push(`<div class="guard form" data-id="${e.id}"><div class="g-head">${I.key || I.warn}<b>Hark is waiting on a form</b><time>${timeOf(e.t)}</time></div>
          <div class="g-body">${esc(e.text)}</div>${readonly ? '' : '<div class="g-acts"><button class="btn" data-act="copy-token">Copy harkmcp token</button><span>Paste it into Hark\'s secure form, never into the chat.</span></div>'}</div>`);
      } else if (e.kind === 'usage_guard') {
        html.push(`<div class="guard" data-id="${e.id}"><div class="g-head">${I.warn || '⚠'}<b>Hark usage is running low</b><time>${timeOf(e.t)}</time></div>
          <div class="g-body">${esc(e.text)}</div>
          ${readonly ? '' : '<div class="g-acts"><button class="btn" data-act="switch-account">Switch account…</button><span>You pick the account. Hark there reads AGENTS.md and HANDOFF.md and catches up.</span></div>'}</div>`);
      } else {
        html.push(`<div class="sys${e.kind === 'warning' ? ' warn' : ''}"><span title="${esc(e.text)}">${esc(e.text)} · ${timeOf(e.t)}</span></div>`);
      }
      prevRole = e.role;
    }
    flush();
    log.innerHTML = html.join('');
    if (stick || atBottom) log.scrollTop = log.scrollHeight;
  }

  function welcome() {
    const running = !!status;
    const url = status && status.url;
    const tunnelOk = status && status.tunnel === 'online';
    return `<div class="welcome">
      <div class="logo">${I.hark}</div>
      <h2>Let Hark reach this computer</h2>
      <p>Hark's messages and every command it runs show up here, live. You can reply right in this chat.</p>
      <div class="steps">
        <div class="step ${running ? 'done' : ''}"><span class="n">${running ? I.check : '1'}</span>
          <div class="txt">harkmcp is ${running ? 'running' : 'not running'}<small>${running ? 'Version ' + esc(status.version) + ', in the background' : 'Start it to continue'}</small></div>
          ${running ? '' : '<button class="btn" data-act="start">Start</button>'}</div>
        <div class="step ${tunnelOk ? 'done' : ''}"><span class="n">${tunnelOk ? I.check : '2'}</span>
          <div class="txt">Public address<small>${url ? `<code>${esc(url)}</code>` : running ? 'Opening the tunnel…' : 'Waiting for the server'}</small></div>
          ${url ? `<button class="btn secondary" data-act="copy-url">Copy</button>` : running ? `<button class="btn secondary" data-act="ngrok" title="Use ngrok when Cloudflare's tunnel is blocked">Use ngrok</button>` : ''}</div>
        <div class="step"><span class="n">3</span>
          <div class="txt">Connect Hark<small>Paste the setup message to Hark, then the token into Hark's secure form.</small></div>
          <div style="display:flex;flex-direction:column;gap:5px"><button class="btn" data-act="copy-setup" ${url ? '' : 'disabled'}>Copy message</button>
          <button class="btn secondary" data-act="copy-token" ${running ? '' : 'disabled'}>Copy token</button></div></div>
      </div>
    </div>`;
  }

  function renderStatus() {
    let cls = 'off', text = 'Server stopped', title = '';
    if (status) {
      const t = status.tunnel;
      if (t === 'online') { cls = 'online'; text = 'Online'; title = status.url; }
      else if (t === 'off') { cls = 'online'; text = status.url ? 'Online' : 'Local only'; title = status.url || 'No tunnel'; }
      else if (t === 'error') { cls = 'off'; text = 'Tunnel error'; title = status.tunnel_error || ''; }
      else { cls = 'busy'; text = t === 'reconnecting' ? 'Reconnecting tunnel…' : 'Opening tunnel…'; }
      if (status.read_only) text += ' · read-only';
      const hl = status.hark_link;
      if (hl && hl.enabled) { title = (title ? title + '\n' : '') + 'Your messages go to Hark: ' + (hl.conversation_title || 'Main chat'); }
      if (hl && hl.enabled) { text += ' · notifies Hark'; title = (title ? title + '\n' : '') + 'Your replies send “check messages” to ' + (hl.conversation_title || 'your Hark chat') + (hl.error ? '\nLast error: ' + hl.error : ''); }
    } else if (connected) { cls = 'busy'; text = 'Connecting…'; }
    statusEl.className = 'status ' + cls;
    statusEl.innerHTML = `<span class="dot"></span><span>${esc(text)}</span>`;
    statusEl.title = title;
    const cl = status && status.conv_link, clEl = $('#convlink');
    if (clEl) {
      if (cl && cl.conversation) {
        clEl.style.display = 'inline-flex';
        clEl.innerHTML = `${I.link}<span class="nm">${esc(cl.title || 'Hark chat')}</span>${cl.account_label ? acctTag({ account: cl.account_label }) : ''}`;
        clEl.title = `On ${cl.account_label || 'this account'}, this conversation is linked to the Hark chat “${cl.title || ''}”.` + (status.conv_links > 1 ? `\nIt's also linked to chats on ${status.conv_links - 1} other account${status.conv_links > 2 ? 's' : ''}; switching accounts picks those up.` : '') + '\nClick to link it to another chat on this account.';
      } else if (status && status.hark_link && status.hark_link.enabled) {
        clEl.style.display = 'inline-flex';
        clEl.innerHTML = `${I.link}<span class="nm">Not linked on this account</span>`;
        clEl.title = 'This conversation links to this account\'s Hark chat when you send your first message from it. Click to choose a chat now.';
      } else { clEl.style.display = 'none'; }
    }
    waitingEl.classList.toggle('on', waiting && !readonly);
    box.classList.toggle('attn', waiting && !readonly);
  }

  function renderBanners(b) {
    banners.innerHTML = (b || []).map(x => `<div class="banner ${x.level}">${x.level === 'warn' ? I.warn : I.hark}
      <div class="grow">${x.html}</div>${x.action ? `<button class="btn" data-act="${x.action}">${esc(x.label)}</button>` : ''}</div>`).join('');
  }

  // ---------- events ----------
  function send() {
    const text = input.value.trim();
    if ((!text && !pending.length) || readonly) return;
    vscode.postMessage({ type: 'send', ide: ideOn, text, files: pending.map(f => ({ name: f.name, path: f.path, data: f.data, mime: f.mime })) });
    input.value = '';
    pending = []; renderChips();
    autosize();
  }
  const fmtSize = n => n == null ? '' : n >= 1048576 ? (n / 1048576).toFixed(1) + ' MB' : n >= 1024 ? Math.round(n / 1024) + ' KB' : n + ' B';
  const isImg = n => /\.(png|jpe?g|gif|webp|bmp|svg)$/i.test(n || '');
  const saved = vscode.getState() || {};
  let ideOn = saved.wsctx === true, ide = null;
  const ctxEl = $('#ctx');
  function renderIde() {
    if (!ctxEl) return;
    const avail = !!(ide && ide.enabled && ide.workspace);
    if (!avail) { ctxEl.className = 'wsctx'; ctxEl.innerHTML = ''; return; }
    ctxEl.className = 'wsctx avail' + (ideOn ? ' on' : '');
    ctxEl.title = ideOn
      ? `Hark gets an overview of the ${ide.workspace} workspace with each message (folders, git branch and changes, open files, problems). Click to turn off.`
      : `Click to send Hark an overview of the ${ide.workspace} workspace with your messages.`;
    const extra = [];
    if (ide.branch) extra.push(`⎇ ${esc(ide.branch)}`);
    if (ide.errors) extra.push(`<span class="err">${ide.errors} err</span>`);
    ctxEl.innerHTML = `${I.folder}<span class="nm">${esc(ide.workspace)}</span>${ideOn && extra.length ? '<small>' + extra.join(' · ') + '</small>' : ''}<span class="sw"></span>`;
  }
  function renderChips() {
    chipsEl.innerHTML = pending.map((f, i) => `<span class="chip" title="${esc(f.path || f.name)}">${f.preview ? `<img src="${f.preview}" alt="">` : I.file}
      <span class="nm">${esc(f.name)}</span><small>${fmtSize(f.size)}</small><button class="x" data-act="unattach" data-i="${i}" title="Remove">${I.x}</button></span>`).join('');
    chipsEl.style.display = pending.length ? 'flex' : 'none';
    autosize();
  }
  function addFiles(list) {
    for (const f of list) {
      if (pending.length >= 20) { toast('20 files at most'); break; }
      if (f.path && pending.some(p => p.path === f.path)) continue;
      pending.push(f);
    }
    renderChips(); input.focus();
  }
  function readBlob(file, name) {
    if (file.size > MAX_PASTE) { toast(`${name} is too big to paste; use the paperclip`); return; }
    const r = new FileReader();
    r.onload = () => addFiles([{ name, data: r.result, mime: file.type || undefined, size: file.size, preview: /^image\//.test(file.type) ? r.result : undefined }]);
    r.readAsDataURL(file);
  }
  function autosize() {
    input.style.height = 'auto';
    input.style.height = Math.min(160, input.scrollHeight) + 'px';
    sendBtn.disabled = (!input.value.trim() && !pending.length) || readonly;
  }
  function toast(t) {
    toastEl.textContent = t; toastEl.classList.add('on');
    clearTimeout(toast.h); toast.h = setTimeout(() => toastEl.classList.remove('on'), 1600);
  }

  input.addEventListener('input', autosize);
  input.addEventListener('keydown', ev => { if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); send(); } });
  sendBtn.addEventListener('click', send);
  input.addEventListener('paste', ev => {
    const items = [...(ev.clipboardData?.items || [])].filter(i => i.kind === 'file');
    if (!items.length) return;
    ev.preventDefault();
    let n = 0;
    for (const it of items) {
      const f = it.getAsFile(); if (!f) continue;
      const ext = (f.type.split('/')[1] || 'bin').replace('jpeg', 'jpg').replace(/[^a-z0-9]/gi, '');
      const name = f.name && f.name !== 'image.png' ? f.name : `pasted-${new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14)}${n++ ? '-' + n : ''}.${ext}`;
      readBlob(f, name);
    }
  });
  ['dragenter', 'dragover'].forEach(t => document.addEventListener(t, ev => { ev.preventDefault(); if (!readonly) boxEl.classList.add('drop'); }));
  ['dragleave', 'dragend'].forEach(t => document.addEventListener(t, ev => { if (!ev.relatedTarget) boxEl.classList.remove('drop'); }));
  document.addEventListener('drop', ev => {
    ev.preventDefault(); boxEl.classList.remove('drop');
    if (readonly) return;
    const dt = ev.dataTransfer; if (!dt) return;
    const uriList = dt.getData('text/uri-list') || dt.getData('application/vnd.code.uri-list') || '';
    const uris = uriList.split(/\r?\n/).map(s => s.trim()).filter(s => s && !s.startsWith('#'));
    if (uris.length) { vscode.postMessage({ type: 'drop-uris', uris }); return; }
    for (const f of [...(dt.files || [])]) readBlob(f, f.name || 'file');
  });

  document.addEventListener('click', ev => {
    const a = ev.target.closest('a');
    if (a) { ev.preventDefault(); vscode.postMessage({ type: 'link', url: a.href }); return; }
    const t = ev.target.closest('[data-act]');
    if (!menu.contains(ev.target) && !ev.target.closest('#more-btn')) menu.classList.remove('open');
    if (!histMenu.contains(ev.target) && !ev.target.closest('#hist-btn')) histMenu.classList.remove('open');
    if (!t) return;
    const act = t.dataset.act;
    const card = t.closest('[data-id]');
    switch (act) {
      case 'toggle': {
        const id = card.dataset.id;
        if (card.classList.contains('collapsed')) { collapsed.delete(id); expanded.add(id); }
        else if (card.classList.contains('expanded')) { expanded.delete(id); collapsed.add(id); }
        else { expanded.add(id); }
        render(false); break;
      }
      case 'attach': vscode.postMessage({ type: 'pick-files' }); break;
      case 'unattach': pending.splice(+t.dataset.i, 1); renderChips(); break;
      case 'ide-toggle': ideOn = !ideOn; vscode.setState({ ...(vscode.getState() || {}), wsctx: ideOn }); renderIde(); break;
      case 'open-file': vscode.postMessage({ type: 'open-file', media: t.dataset.media, mime: t.dataset.mime }); break;
      case 'zoom-att': lightbox.querySelector('img').src = t.src; lightbox.classList.add('open'); break;
      case 'toggle-live': {
        const id = card.dataset.id;
        if (card.classList.contains('open')) { expanded.delete(id); collapsed.add(id); } else { collapsed.delete(id); expanded.add(id); }
        render(false); break;
      }
      case 'copy-out': vscode.postMessage({ type: 'copy', text: events.get(card.dataset.id)?.output || '' }); toast('Output copied'); break;
      case 'more-acts': shownActs.add(card.dataset.id); render(false); break;
      case 'zoom': lightbox.querySelector('img').src = t.src; lightbox.classList.add('open'); break;
      case 'menu': menu.classList.toggle('open'); histMenu.classList.remove('open'); break;
      case 'history': histMenu.classList.toggle('open'); menu.classList.remove('open'); vscode.postMessage({ type: 'history' }); break;
      case 'open-conv': histMenu.classList.remove('open'); vscode.postMessage({ type: 'open', name: t.dataset.name }); break;
      case 'back': vscode.postMessage({ type: 'open', name: 'current' }); break;
      default: menu.classList.remove('open'); vscode.postMessage({ type: 'command', command: act });
        if (act === 'copy-url' || act === 'copy-token' || act === 'copy-setup') toast('Copied');
    }
  });
  lightbox.addEventListener('click', () => lightbox.classList.remove('open'));

  window.addEventListener('message', ({ data: m }) => {
    switch (m.type) {
      case 'all':
        events = new Map(m.events.map(e => [e.id, e]));
        readonly = !!m.readonly;
        roBar.style.display = readonly ? 'flex' : 'none';
        if (readonly) roBar.querySelector('.grow').textContent = m.title || 'Earlier conversation';
        input.disabled = readonly;
        input.placeholder = readonly ? 'Earlier conversation (read only)' : 'Reply to Hark…';
        autosize(); render(true); renderStatus(); break;
      case 'events': for (const e of m.events) events.set(e.id, e); render(false); break;
      case 'ide': ide = m; renderIde(); break;
      case 'toast': toast(m.text); break;
      case 'state':
        status = m.status || null; connected = !!m.connected; waiting = !!m.waiting;
        renderStatus(); renderBanners(m.banners);
        if (!events.size) render(false);
        break;
      case 'accounts': renderAccount(m); break;
      case 'picked': addFiles(m.files.map(f => ({ ...f, mime: undefined }))); break;
      case 'send-failed':
        if (!input.value) input.value = m.text || '';
        if (!pending.length && m.files) { pending = m.files.map(f => ({ ...f, preview: f.data && /^data:image\//.test(f.data) ? f.data : undefined })); renderChips(); }
        autosize(); break;
      case 'sent': break;
      case 'media': media.set(m.name, m.src); render(false); break;
      case 'history':
        histMenu.innerHTML = '<button data-act="back"><b>Current conversation</b></button><hr>' + (m.items.length ? m.items.map(i =>
          `<button class="hist" data-act="open-conv" data-name="${esc(i.name)}"><span>${esc(i.preview || '(no messages)')}</span>
           <small>${esc(new Date(i.started).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }))} · ${i.messages} messages${(i.links || []).filter(l => l.conversation).map(l => ' · ↔ ' + esc(l.title || 'Hark chat') + (l.account_label ? ' (' + esc(l.account_label.split('@')[0]) + ')' : '')).join('')}</small></button>`).join('')
          : '<div class="empty-hist">No other conversations yet. “New conversation” keeps this one here. Open any of them to continue it.</div>');
        break;
      case 'focus': input.focus(); break;
    }
  });

  autosize();
  vscode.postMessage({ type: 'ready' });
})();
