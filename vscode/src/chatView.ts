// The Hark chat view: the saved conversation, live, with a composer to reply.
import * as vscode from 'vscode';
import * as path from 'path';
import { HOME } from './server';
import { HarkAccounts } from './harkAccounts';
import { Bridge, ChatEvent, ideContext } from './bridge';

interface Banner { level: 'warn' | 'info'; html: string; action?: string; label?: string }

const ICONS = {
  clip: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M13.5 7.5l-5.3 5.3a3.2 3.2 0 0 1-4.5-4.5l5.6-5.6a2.1 2.1 0 0 1 3 3l-5.6 5.6a1 1 0 0 1-1.5-1.5l5-5"/></svg>',
  history: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M2.5 8a5.5 5.5 0 1 0 1.6-3.9"/><path d="M2.5 2.5v2.6h2.6"/><path d="M8 5v3.2l2.2 1.3"/></svg>',
  plus: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M8 3v10M3 8h10"/></svg>',
  more: '<svg viewBox="0 0 16 16" fill="currentColor"><circle cx="3.5" cy="8" r="1.3"/><circle cx="8" cy="8" r="1.3"/><circle cx="12.5" cy="8" r="1.3"/></svg>',
  link: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M6.8 9.2a2.8 2.8 0 0 0 4 0l2.2-2.2a2.8 2.8 0 0 0-4-4l-.8.8"/><path d="M9.2 6.8a2.8 2.8 0 0 0-4 0L3 9a2.8 2.8 0 0 0 4 4l.8-.8"/></svg>',
  key: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4"><circle cx="5" cy="11" r="2.5"/><path d="M6.8 9.2L13 3m-2.2 2.2l1.6 1.6"/></svg>',
  globe: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3"><circle cx="8" cy="8" r="6"/><path d="M2 8h12M8 2c2 2 2 10 0 12M8 2c-2 2-2 10 0 12"/></svg>',
  restart: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M13.5 8a5.5 5.5 0 1 1-1.6-3.9"/><path d="M13.5 2.5v2.6h-2.6"/></svg>',
  stop: '<svg viewBox="0 0 16 16" fill="currentColor"><rect x="4" y="4" width="8" height="8" rx="1.5"/></svg>',
  log: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M3 4h10M3 8h10M3 12h6"/></svg>',
  gear: '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3"><circle cx="8" cy="8" r="2.2"/><path d="M8 1.8v1.7M8 12.5v1.7M1.8 8h1.7M12.5 8h1.7M3.6 3.6l1.2 1.2M11.2 11.2l1.2 1.2M3.6 12.4l1.2-1.2M11.2 4.8l1.2-1.2"/></svg>',
  send: '<svg viewBox="0 0 16 16" fill="currentColor"><path d="M2.2 2.4a.6.6 0 0 1 .8-.7l11 5.6a.8.8 0 0 1 0 1.4L3 14.3a.6.6 0 0 1-.8-.7L3.5 9 9 8 3.5 7z"/></svg>',
};

export class ChatView implements vscode.WebviewViewProvider {
  static readonly id = 'harkmcp.chat';
  private view: vscode.WebviewView | undefined;
  private events = new Map<string, ChatEvent>();
  private viewing = 'current';
  private mediaCache = new Map<string, string>();

  constructor(private readonly ctx: vscode.ExtensionContext, private readonly bridge: Bridge, private readonly accounts: HarkAccounts) {
    accounts.onChange(snap => this.post({ type: 'accounts', ...snap }));
    ctx.subscriptions.push(
      vscode.workspace.onDidChangeWorkspaceFolders(() => this.pushIde()),
      vscode.languages.onDidChangeDiagnostics(() => this.pushIde()),
      vscode.workspace.onDidChangeConfiguration(e => e.affectsConfiguration('harkmcp.sendIdeContext') && this.pushIde()));
    bridge.onChange(({ events, reset }) => {
      if (reset) { this.events.clear(); }
      for (const e of events) {
        const fresh = !reset && !this.events.has(e.id) && Date.now() - new Date((e as any).t || 0).getTime() < 60_000;
        this.events.set(e.id, e);
        if (fresh && e.kind === 'usage_guard') {
          void vscode.window.showWarningMessage(`Hark: ${e.text}`, 'Switch account…').then(a => a && vscode.commands.executeCommand('harkmcp.switchAndHandoff'));
        } else if (fresh && e.kind === 'hark_form') {
          void vscode.window.showInformationMessage(`Hark: ${e.text}`, 'Copy harkmcp token').then(a => a && vscode.commands.executeCommand('harkmcp.copyToken'));
        }
      }
      if (this.viewing === 'current' && (events.length || reset)) {
        this.post(reset ? { type: 'all', events: this.sorted() } : { type: 'events', events });
      }
      this.pushState();
      this.notifyNew(events, reset);
    });
    bridge.onConnection(c => {
      this.pushState();
      if (c && this.offlineMiss && this.viewing === 'current') {
        this.offlineMiss = false;
        this.post({ type: 'all', events: this.sorted(), readonly: false });
      }
    });
  }

  private sorted(): ChatEvent[] { return [...this.events.values()].sort((a, b) => a.seq - b.seq); }
  private post(msg: unknown): void { void this.view?.webview.postMessage(msg); }

  private offlineMiss = false;
  private ideTimer: NodeJS.Timeout | undefined;
  /** Shows the context pill in the composer: what goes to Hark with the next message. */
  pushIde(): void {
    clearTimeout(this.ideTimer);
    this.ideTimer = setTimeout(() => {
      const on = vscode.workspace.getConfiguration('harkmcp').get<boolean>('sendIdeContext', true);
      const c = ideContext();
      this.post({ type: 'ide', enabled: on && !!c, workspace: c?.name ?? '', errors: c?.errors ?? 0, branch: c?.git_branch ?? '' });
    }, 250);
  }

  private notifyNew(events: ChatEvent[], reset: boolean) {
    if (reset || this.view?.visible || !vscode.workspace.getConfiguration('harkmcp').get<boolean>('notifyOnMessage')) { return; }
    const fresh = events.filter(e => e.role === 'hark' && !e.seq_updated);
    if (!fresh.length) { return; }
    const last = fresh[fresh.length - 1];
    const text = last.text.replace(/[*`#_>]/g, '').slice(0, 200);
    vscode.window.showInformationMessage(`Hark: ${text}`, last.kind === 'question' ? 'Reply' : 'Open chat')
      .then(p => p && this.reveal(true));
  }

  /** Status, waiting flag and banners for the header. */
  pushState(): void {
    const st = this.bridge.status;
    const banners: Banner[] = [];
    if (!this.bridge.connected) {
      banners.push({ level: 'warn', html: '<b>harkmcp isn’t running.</b> Hark can’t reach this computer.', action: 'start', label: 'Start' });
    } else if (st?.tunnel === 'error') {
      banners.push({ level: 'warn', html: `<b>The tunnel failed.</b> ${escapeHtml(st.tunnel_error || '')}`, action: 'restart', label: 'Restart' });
    } else if (st?.url) {
      const given = this.ctx.globalState.get<string>('urlGivenToHark');
      if (given && given !== st.url) {
        banners.push({ level: 'warn', html: '<b>Your public address changed.</b> Hark still has the old one.', action: 'copy-update', label: 'Copy for Hark' });
      }
    }
    this.post({ type: 'state', status: st, connected: this.bridge.connected, waiting: this.bridge.waiting, banners });
  }

  resolveWebviewView(view: vscode.WebviewView): void {
    this.view = view;
    const media = vscode.Uri.joinPath(this.ctx.extensionUri, 'media');
    view.webview.options = { enableScripts: true, localResourceRoots: [media] };
    const css = view.webview.asWebviewUri(vscode.Uri.joinPath(media, 'chat.css'));
    const js = view.webview.asWebviewUri(vscode.Uri.joinPath(media, 'chat.js'));
    const nonce = [...Array(24)].map(() => Math.random().toString(36)[2]).join('');
    view.webview.html = shellHtml(view.webview.cspSource, nonce, String(css), String(js));

    view.webview.onDidReceiveMessage(async m => {
      try {
        switch (m.type) {
          case 'ready':
            this.post({ type: 'all', events: this.viewing === 'current' ? this.sorted() : await this.bridge.conversation(this.viewing),
              readonly: this.viewing !== 'current' });
            this.pushState();
            this.pushIde();
            this.post({ type: 'accounts', ...this.accounts.state });
            void this.accounts.load();
            break;
          case 'send': {
            const ide = (m.ide === true && vscode.workspace.getConfiguration('harkmcp').get<boolean>('sendIdeContext', true) ? ideContext() : undefined) ?? undefined;
            try { await this.bridge.reply(m.text || '', m.files || [], ide); this.post({ type: 'sent' }); }
            catch (e: any) { this.post({ type: 'send-failed', text: m.text, files: m.files }); throw e; }
            break;
          }
          case 'pick-files': {
            const uris = await vscode.window.showOpenDialog({ canSelectMany: true, openLabel: 'Attach', title: 'Attach files for Hark' });
            if (uris?.length) { this.post({ type: 'picked', files: await Promise.all(uris.map(fileInfo)) }); }
            break;
          }
          case 'drop-uris': {
            const uris = (m.uris as string[]).map(u => { try { return vscode.Uri.parse(u); } catch { return undefined; } })
              .filter((u): u is vscode.Uri => !!u && u.scheme === 'file');
            if (uris.length) { this.post({ type: 'picked', files: await Promise.all(uris.map(fileInfo)) }); }
            break;
          }
          case 'open-file': {
            const uri = vscode.Uri.file(path.join(HOME, 'conversations', 'media', path.basename(m.media)));
            if (/^image\//.test(m.mime || '')) { await vscode.commands.executeCommand('vscode.open', uri); }
            else { await vscode.commands.executeCommand('revealFileInOS', uri).then(undefined, () => vscode.commands.executeCommand('vscode.open', uri)); }
            break;
          }
          case 'copy': await vscode.env.clipboard.writeText(m.text); break;
          case 'link': void vscode.env.openExternal(vscode.Uri.parse(m.url)); break;
          case 'media': {
            let src = this.mediaCache.get(m.name);
            if (!src) { src = await this.bridge.media(m.name); this.mediaCache.set(m.name, src); }
            this.post({ type: 'media', name: m.name, src });
            break;
          }
          case 'history': this.post({ type: 'history', items: await this.bridge.history() }); break;
          case 'open': {
            // Every conversation stays writable: opening an earlier one resumes it as the live one.
            this.viewing = 'current';
            if (m.name !== 'current') {
              const r: any = await this.bridge.resume(m.name);
              void this.accounts.load();
              this.post({ type: 'toast', text: r?.followed && r.link?.title ? `Resumed · linked to ${r.link.title}` : 'Resumed · previous conversation saved to history' });
            }
            else { this.post({ type: 'all', events: this.sorted(), readonly: false }); }
            break;
          }
          case 'command': await this.command(m.command); break;
        }
      } catch (e: any) {
        // While the server is still starting, requests from the chat can't connect yet. That isn't
        // worth a popup: the chat refreshes on its own once the server is up.
        if ((e?.offline || !this.bridge.connected) && m.type !== 'send') { this.offlineMiss = true; return; }
        vscode.window.showWarningMessage(`Hark: ${e.message}`);
      }
    });
    view.onDidChangeVisibility(() => view.visible && this.pushState());
  }

  private async command(cmd: string) {
    const map: Record<string, string> = {
      'start': 'harkmcp.start', 'restart': 'harkmcp.restart', 'stop': 'harkmcp.stop', 'new': 'harkmcp.newConversation',
      'connect': 'harkmcp.connect', 'log': 'harkmcp.showLog', 'settings': 'harkmcp.openSettings', 'rotate': 'harkmcp.rotateToken',
      'copy-url': 'harkmcp.copyUrl', 'copy-token': 'harkmcp.copyToken', 'copy-setup': 'harkmcp.copySetup', 'copy-update': 'harkmcp.copySetup',
      'ngrok': 'harkmcp.setupNgrok',
      'link-hark': 'harkmcp.linkHark', 'toggle-notify': 'harkmcp.toggleHarkNotify', 'accounts': 'harkmcp.harkAccounts',
      'pick-chat': 'harkmcp.pickNotifyChat', 'add-account': 'harkmcp.addHarkAccount', 'notify-text': 'harkmcp.editNotifyText',
      'switch-account': 'harkmcp.switchAndHandoff',
    };
    if (map[cmd]) { await vscode.commands.executeCommand(map[cmd]); }
    this.pushState();
  }

  async newConversation(): Promise<void> {
    await this.bridge.newConversation();
    this.viewing = 'current';
  }

  reveal(focusInput = false): void {
    if (this.view) { this.view.show(false); }
    else { void vscode.commands.executeCommand('harkmcp.chat.focus'); }
    if (focusInput) { setTimeout(() => this.post({ type: 'focus' }), 300); }
  }
}

function escapeHtml(s: string) {
  return s.replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]!));
}

export function shellHtml(cspSource: string, nonce: string, css: string, js: string): string {
  return `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src ${cspSource} 'unsafe-inline'; font-src ${cspSource}; script-src 'nonce-${nonce}'; img-src ${cspSource} data:;">
<link rel="stylesheet" href="${css}"></head><body>
<div class="top">
  <span id="status" class="status off"><span class="dot"></span><span>Starting…</span></span>
  <button id="convlink" class="convlink" data-act="pick-chat" style="display:none"></button>
  <span class="spacer"></span>
  <button class="icon-btn" id="hist-btn" data-act="history" title="Conversations (open one to continue it)">${ICONS.history}</button>
  <button class="icon-btn" data-act="new" title="New conversation">${ICONS.plus}</button>
  <button class="icon-btn" id="more-btn" data-act="menu" title="More">${ICONS.more}</button>
</div>
<div id="acct" class="acct" style="display:none"></div>
<div class="menu" id="menu">
  <button data-act="copy-setup">${ICONS.link}Copy setup message for Hark</button>
  <button data-act="copy-url">${ICONS.globe}Copy public URL</button>
  <button data-act="copy-token">${ICONS.key}Copy token</button>
  <hr>
  <button data-act="restart">${ICONS.restart}Restart server</button>
  <button data-act="stop">${ICONS.stop}Stop server</button>
  <button data-act="rotate">${ICONS.key}Issue a new token…</button>
  <hr>
  <button data-act="log">${ICONS.log}Server log</button>
  <button data-act="accounts">${ICONS.key}Hark accounts &amp; usage…</button>
  <button data-act="pick-chat">${ICONS.link}Choose the Hark chat for my messages…</button>
  <button data-act="toggle-notify">${ICONS.link}Send my messages to Hark on/off</button>
  <button data-act="notify-text">${ICONS.link}Edit the message text…</button>
  <button data-act="ngrok">${ICONS.globe}Set up ngrok tunnel</button>
  <button data-act="settings">${ICONS.gear}Settings</button>
</div>
<div class="menu history" id="history"></div>
<div class="readonly-bar" id="readonly" style="display:none"><span class="grow"></span><button class="btn secondary" data-act="back">Back to current</button></div>
<div id="banners"></div>
<main id="log"></main>
<div class="composer">
  <div class="waiting" id="waiting"><span class="dot"></span>Hark is waiting for your reply</div>
  <div class="tools"><button class="wsctx" id="ctx" data-act="ide-toggle"></button></div>
  <div class="chips" id="chips"></div>
    <div class="box" id="box">
    <button class="attach" id="attach" data-act="attach" title="Attach files (or paste / drop them)">${ICONS.clip}</button>
    <textarea id="input" rows="1" placeholder="Reply to Hark…"></textarea>
    <button class="send" id="send" title="Send (Enter)">${ICONS.send}</button>
  </div>
  <div class="hint"><span id="hint-left">Enter to send · Shift+Enter for a new line</span><span>Saved on this computer</span></div>
</div>
<div class="lightbox" id="lightbox"><img alt=""></div>
<div class="toast" id="toast"></div>
<script nonce="${nonce}" src="${js}"></script></body></html>`;
}

async function fileInfo(uri: vscode.Uri): Promise<{ name: string; path: string; size: number }> {
  let size = 0;
  try { size = (await vscode.workspace.fs.stat(uri)).size; } catch { /* unreadable */ }
  return { name: path.basename(uri.fsPath), path: uri.fsPath, size };
}
