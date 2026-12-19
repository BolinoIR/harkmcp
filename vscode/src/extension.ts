import * as vscode from 'vscode';
import { Bridge } from './bridge';
import { ChatView } from './chatView';
import { readConfig, readStatus, ServerManager } from './server';
import { HarkTerminal } from './terminal';

export async function activate(ctx: vscode.ExtensionContext): Promise<void> {
  const cfg = () => vscode.workspace.getConfiguration('harkmcp');
  const server = new ServerManager(ctx);
  const terminal = new HarkTerminal();
  const version = (ctx.extension.packageJSON as { version: string }).version;
  const bridge = new Bridge(() => cfg().get<number>('port') || 8765, terminal, version);
  const chat = new ChatView(ctx, bridge, () => server.running);

  const status = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 100);
  status.command = 'harkmcp.openChat';
  const paint = () => {
    const st = readStatus();
    const url = cfg().get<string>('publicUrl') || st?.url || '';
    if (bridge.connected) {
      status.text = '$(radio-tower) Hark';
      status.tooltip = url ? `Hark can reach this computer at\n${url}\nClick to open the chat.` : 'harkmcp is running locally. Click to open the chat.';
      status.backgroundColor = undefined;
    } else {
      status.text = '$(debug-disconnect) Hark';
      status.tooltip = 'harkmcp server is not running. Click to open the chat.';
      status.backgroundColor = new vscode.ThemeColor('statusBarItem.warningBackground');
    }
    status.show();
    chat.pushStatus();
  };

  ctx.subscriptions.push(
    server, terminal, bridge, status,
    vscode.window.registerWebviewViewProvider(ChatView.id, chat, { webviewOptions: { retainContextWhenHidden: true } }),
    bridge.onConnection(paint),
    server.onDidChange(paint),

    vscode.commands.registerCommand('harkmcp.openChat', () => chat.reveal()),
    vscode.commands.registerCommand('harkmcp.start', () => server.start()),
    vscode.commands.registerCommand('harkmcp.stop', () => server.stop()),
    vscode.commands.registerCommand('harkmcp.restart', async () => { await server.stop(); await new Promise(r => setTimeout(r, 800)); await server.start(); }),
    vscode.commands.registerCommand('harkmcp.showLog', () => server.log.show()),
    vscode.commands.registerCommand('harkmcp.newConversation', async () => {
      try { await chat.newConversation(); } catch { vscode.window.showWarningMessage('Hark: the server is not running.'); }
    }),
    vscode.commands.registerCommand('harkmcp.copyConnection', async () => {
      const st = readStatus();
      const conf = readConfig();
      const url = cfg().get<string>('publicUrl') ? cfg().get<string>('publicUrl')!.replace(/\/$/, '') + '/mcp' : st?.url;
      if (!url || !conf?.token) { vscode.window.showWarningMessage('Hark: start the server first.'); return; }
      if (url.startsWith('http://127')) {
        vscode.window.showWarningMessage('Hark: the server has no public URL. Set harkmcp.tunnel to cloudflare-quick, or set harkmcp.publicUrl.');
        return;
      }
      const pick = await vscode.window.showQuickPick([
        { label: 'Copy message for Hark', detail: 'Paste it into Hark; Hark then asks for the token on a secure form.', id: 'msg' },
        { label: 'Copy token only', detail: 'For the secure key form Hark shows you.', id: 'token' },
        { label: 'Copy URL only', detail: url, id: 'url' },
      ], { title: 'Connect Hark to this computer' });
      if (!pick) { return; }
      const text = pick.id === 'token' ? conf.token : pick.id === 'url' ? url
        : `Add my harkmcp MCP server (streamable HTTP) at ${url} with bearer-token auth. Ask me for the token on the secure key form.`;
      await vscode.env.clipboard.writeText(text);
      vscode.window.showInformationMessage(pick.id === 'token' ? 'Token copied. Paste it only into Hark\'s secure form.' : 'Copied.');
    }),
    vscode.commands.registerCommand('harkmcp.rotateToken', async () => {
      const ok = await vscode.window.showWarningMessage('Issue a new token? Hark stops working until you give it the new one.', { modal: true }, 'New token');
      if (ok !== 'New token') { return; }
      await server.runOnce(['rotate-token']);
      await vscode.commands.executeCommand('harkmcp.restart');
      vscode.window.showInformationMessage('New token issued. Run "Hark: Copy Connection Details" to give it to Hark.');
    }),
    vscode.workspace.onDidChangeConfiguration(e => {
      if (e.affectsConfiguration('harkmcp.showTerminal') || e.affectsConfiguration('harkmcp.confirmCommands')) {
        void bridge.hello().catch(() => undefined);
      }
      if (['port', 'tunnel', 'tunnelName', 'publicUrl', 'readOnly', 'allowInputControl', 'allowScreenshots', 'allowedFolders', 'serverPath']
        .some(k => e.affectsConfiguration(`harkmcp.${k}`)) && server.running) {
        vscode.window.showInformationMessage('Hark: restart the server to apply the new settings.', 'Restart')
          .then(p => p && vscode.commands.executeCommand('harkmcp.restart'));
      }
    }),
  );

  bridge.start();
  paint();
  if (cfg().get<boolean>('autoStart')) { await server.start(); }

  // If the window that owned the server closes, another window picks it back up.
  const watchdog = setInterval(async () => {
    if (cfg().get<boolean>('autoStart') && !server.running && !(await server.health(cfg().get<number>('port') || 8765))) {
      await server.start();
    }
  }, 30_000);
  ctx.subscriptions.push({ dispose: () => clearInterval(watchdog) });

  if (!ctx.globalState.get('welcomed')) {
    await ctx.globalState.update('welcomed', true);
    const pick = await vscode.window.showInformationMessage(
      'Hark MCP is running. Connect it to Hark once and Hark can reach this computer; its messages show up in the Hark chat.',
      'Connect Hark', 'Open chat');
    if (pick === 'Connect Hark') { void vscode.commands.executeCommand('harkmcp.copyConnection'); }
    if (pick === 'Open chat') { chat.reveal(); }
  }
}

export function deactivate(): void { /* disposables clean up */ }
