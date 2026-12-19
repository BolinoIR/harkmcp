// The "Hark" chat panel: the saved conversation, live, with a box to reply.
import * as vscode from 'vscode';
import { Bridge, ChatEvent } from './bridge';
import { readConfig, readStatus } from './server';

export class ChatView implements vscode.WebviewViewProvider {
  static readonly id = 'harkmcp.chat';
  private view: vscode.WebviewView | undefined;
  private events = new Map<string, ChatEvent>();
  private viewing = 'current';

  constructor(private readonly ctx: vscode.ExtensionContext, private readonly bridge: Bridge,
              private readonly isRunning: () => boolean) {
    bridge.onEvents(({ events, reset }) => {
      if (reset) { this.events.clear(); }
      for (const e of events) { this.events.set(e.id, e); }
      if (this.viewing === 'current') { this.post({ type: reset ? 'all' : 'events', events: reset ? this.sorted() : events }); }
      const fromHark = events.filter(e => e.role === 'hark');
      if (!reset && fromHark.length && !this.view?.visible &&
          vscode.workspace.getConfiguration('harkmcp').get<boolean>('notifyOnMessage')) {
        const last = fromHark[fromHark.length - 1];
        vscode.window.showInformationMessage(`Hark: ${last.text.slice(0, 180)}`, 'Open chat')
          .then(p => p && vscode.commands.executeCommand('harkmcp.openChat'));
      }
    });
    bridge.onConnection(() => this.pushStatus());
  }

  private sorted(): ChatEvent[] { return [...this.events.values()].sort((a, b) => a.seq - b.seq); }

  pushStatus(): void {
    const st = readStatus();
    const url = vscode.workspace.getConfiguration('harkmcp').get<string>('publicUrl') || st?.url || '';
    this.post({ type: 'status', connected: this.bridge.connected, running: this.isRunning() || this.bridge.connected,
      url: url && !url.startsWith('http://127') ? url : '' });
  }

  private post(msg: unknown): void { void this.view?.webview.postMessage(msg); }

  resolveWebviewView(view: vscode.WebviewView): void {
    this.view = view;
    const media = vscode.Uri.joinPath(this.ctx.extensionUri, 'media');
    view.webview.options = { enableScripts: true, localResourceRoots: [media] };
    const css = view.webview.asWebviewUri(vscode.Uri.joinPath(media, 'chat.css'));
    const js = view.webview.asWebviewUri(vscode.Uri.joinPath(media, 'chat.js'));
    const nonce = Math.random().toString(36).slice(2) + Date.now().toString(36);
    view.webview.html = `<!DOCTYPE html><html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src ${view.webview.cspSource}; script-src 'nonce-${nonce}'; img-src ${view.webview.cspSource} data:;">
<link rel="stylesheet" href="${css}"></head><body>
<header>
  <span id="dot" class="dot off"></span><span id="state">Starting…</span>
  <span class="spacer"></span>
  <select id="history" title="Saved conversations"><option value="current">Current chat</option></select>
  <button id="copy" title="Copy the URL and token to connect Hark">Connect Hark</button>
</header>
<main id="log"><div class="empty">No messages yet. Once Hark is connected, its messages and commands appear here.</div></main>
<footer>
  <textarea id="input" rows="2" placeholder="Reply to Hark… (Enter to send, Shift+Enter for a new line)"></textarea>
  <button id="send" title="Send">Send</button>
</footer>
<script nonce="${nonce}" src="${js}"></script></body></html>`;

    view.webview.onDidReceiveMessage(async m => {
      try {
        switch (m.type) {
          case 'ready':
            this.post({ type: 'all', events: this.sorted() });
            this.pushStatus();
            void this.refreshHistory();
            break;
          case 'send':
            await this.bridge.reply(m.text);
            break;
          case 'copy':
            await vscode.commands.executeCommand('harkmcp.copyConnection');
            break;
          case 'open':
            this.viewing = m.name;
            this.post({ type: 'all', events: m.name === 'current' ? this.sorted() : await this.bridge.conversation(m.name),
              readonly: m.name !== 'current' });
            break;
          case 'openLink':
            void vscode.env.openExternal(vscode.Uri.parse(m.url));
            break;
        }
      } catch (e: any) {
        this.post({ type: 'error', text: `Couldn't reach the harkmcp server (${e.message}).` });
      }
    });
    view.onDidChangeVisibility(() => view.visible && this.pushStatus());
  }

  async refreshHistory(): Promise<void> {
    try { this.post({ type: 'history', items: await this.bridge.history() }); } catch { /* server down */ }
  }

  async newConversation(): Promise<void> {
    await this.bridge.newConversation();
    this.viewing = 'current';
    await this.refreshHistory();
  }

  reveal(): void {
    if (this.view) { this.view.show(false); }
    else { void vscode.commands.executeCommand('harkmcp.chat.focus'); }
  }

  hasToken(): boolean { return !!readConfig()?.token; }
}
