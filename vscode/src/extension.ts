import * as vscode from 'vscode';
import { readConfig } from './server';
import { Bridge } from './bridge';
import { ChatView } from './chatView';
import { ServerManager } from './server';

export async function activate(ctx: vscode.ExtensionContext): Promise<void> {
  const cfg = () => vscode.workspace.getConfiguration('harkmcp');
  const server = new ServerManager(ctx);
  const version = (ctx.extension.packageJSON as { version: string }).version;
  const bridge = new Bridge(() => server.port(), version, server.log);
  const chat = new ChatView(ctx, bridge);

  const item = vscode.window.createStatusBarItem('harkmcp.status', vscode.StatusBarAlignment.Right, 100);
  item.name = 'Hark';
  item.command = 'harkmcp.openChat';
  const paint = () => {
    const st = bridge.status;
    if (!bridge.connected) {
      item.text = '$(debug-disconnect) Hark';
      item.tooltip = 'harkmcp is not running — click to open the Hark chat';
      item.backgroundColor = new vscode.ThemeColor('statusBarItem.warningBackground');
    } else if (st && st.tunnel !== 'online' && st.tunnel !== 'off') {
      item.text = '$(sync~spin) Hark';
      item.tooltip = st.tunnel === 'error' ? `Tunnel error: ${st.tunnel_error}` : 'Opening the tunnel…';
      item.backgroundColor = undefined;
    } else {
      item.text = bridge.waiting ? '$(comment-discussion) Hark' : '$(radio-tower) Hark';
      item.tooltip = new vscode.MarkdownString(`**Hark can reach this computer**\n\n${st?.url ? `\`${st.url}\`` : 'local only'}` +
        (bridge.waiting ? '\n\nHark is waiting for your reply.' : ''));
      item.backgroundColor = bridge.waiting ? new vscode.ThemeColor('statusBarItem.prominentBackground') : undefined;
    }
    item.show();
  };

  const copy = async (text: string, note: string) => { await vscode.env.clipboard.writeText(text); vscode.window.setStatusBarMessage(`$(check) ${note}`, 2500); };
  const connection = async () => {
    try { return await bridge.connection(); }
    catch { vscode.window.showWarningMessage('Hark: start the server first.'); return undefined; }
  };

  ctx.subscriptions.push(
    server, bridge, item,
    vscode.window.registerWebviewViewProvider(ChatView.id, chat, { webviewOptions: { retainContextWhenHidden: true } }),
    bridge.onConnection(paint),
    bridge.onChange(paint),

    vscode.commands.registerCommand('harkmcp.openChat', () => chat.reveal(true)),
    vscode.commands.registerCommand('harkmcp.start', () => server.start()),
    vscode.commands.registerCommand('harkmcp.stop', () => server.stop()),
    vscode.commands.registerCommand('harkmcp.restart', () => server.restart()),
    vscode.commands.registerCommand('harkmcp.showLog', () => server.showServerLog()),
    vscode.commands.registerCommand('harkmcp.openSettings', () => vscode.commands.executeCommand('workbench.action.openSettings', '@ext:BolinoIR.harkmcp')),
    vscode.commands.registerCommand('harkmcp.newConversation', async () => {
      try { await chat.newConversation(); } catch { vscode.window.showWarningMessage('Hark: the server is not running.'); }
    }),
    vscode.commands.registerCommand('harkmcp.copyUrl', async () => {
      const c = await connection();
      if (!c?.url) { if (c) { vscode.window.showWarningMessage('Hark: there is no public URL yet; the tunnel is still opening.'); } return; }
      await ctx.globalState.update('urlGivenToHark', c.url);
      await copy(c.url, 'URL copied');
      chat.pushState();
    }),
    vscode.commands.registerCommand('harkmcp.copyToken', async () => {
      const c = await connection();
      if (c) { await copy(c.token, 'Token copied — paste it only into Hark’s secure form'); }
    }),
    vscode.commands.registerCommand('harkmcp.copySetup', async () => {
      const c = await connection();
      if (!c?.url) { if (c) { vscode.window.showWarningMessage('Hark: there is no public URL yet; the tunnel is still opening.'); } return; }
      const had = ctx.globalState.get<string>('urlGivenToHark');
      const text = had && had !== c.url
        ? `My harkmcp MCP server moved to ${c.url} — please point the harkmcp server at this URL (same token).`
        : `Add my harkmcp MCP server (streamable HTTP) at ${c.url} with bearer-token auth. Ask me for the token on the secure key form.`;
      await ctx.globalState.update('urlGivenToHark', c.url);
      await copy(text, 'Copied — paste it to Hark');
      chat.pushState();
    }),
    vscode.commands.registerCommand('harkmcp.setupNgrok', async () => {
      const token = await vscode.window.showInputBox({ title: 'Hark: ngrok authtoken', password: true, ignoreFocusOut: true,
        prompt: 'From dashboard.ngrok.com → Your Authtoken', validateInput: v => v.trim().length < 20 ? 'That doesn\u2019t look like an authtoken' : undefined });
      if (!token) { return; }
      const domain = await vscode.window.showInputBox({ title: 'Hark: ngrok domain', ignoreFocusOut: true,
        value: cfg().get<string>('ngrokDomain') || '', prompt: 'Your free static domain from dashboard.ngrok.com → Domains (e.g. name.ngrok-free.app). Leave empty for a random URL.' });
      if (domain === undefined) { return; }
      try {
        await server.run(domain.trim() ? ['ngrok', token.trim(), domain.trim()] : ['ngrok', token.trim()]);
        await cfg().update('ngrokDomain', domain.trim(), vscode.ConfigurationTarget.Global);
        await cfg().update('tunnel', 'ngrok', vscode.ConfigurationTarget.Global);
        await server.restart();
        vscode.window.showInformationMessage('Hark: ngrok is set up. The tunnel is starting.');
      } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
    }),
    vscode.commands.registerCommand('harkmcp.linkHark', async () => {
      if (!(await server.status())) { if (!(await server.start())) { return; } }
      const how = 'Open app.hark.com signed in → F12 → Application → Cookies → https://app.hark.com → copy the value of __Secure-hark.session_token';
      const session = await vscode.window.showInputBox({ title: 'Hark: link your Hark chat (1/2)', password: true, ignoreFocusOut: true,
        prompt: how, placeHolder: '__Secure-hark.session_token value',
        validateInput: v => v.trim().length < 16 ? 'Paste the whole cookie value' : undefined });
      if (!session) { return; }
      let convs: { id: string; title: string; kind: string }[] = [];
      try {
        const r = await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: 'Hark: reading your conversations…' },
          () => bridge.call<{ conversations: typeof convs }>('/bridge/hark/conversations', undefined, 40_000, { 'x-hark-session': session.trim() }));
        convs = r.conversations || [];
      } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); return; }
      const items = convs.map(c => ({ label: c.kind === 'project' ? `$(folder) ${c.title || c.id}` : `$(comment) ${c.title || 'Main chat'}`,
        description: c.kind === 'project' ? 'Project' : 'Main chat', id: c.id, title: c.title || (c.kind === 'project' ? c.id : 'Main chat') }));
      if (!items.length) { items.push({ label: '$(comment) Main chat', description: '', id: '', title: 'Main chat' }); }
      const pick = await vscode.window.showQuickPick(items, { title: 'Hark: link your Hark chat (2/2)', ignoreFocusOut: true,
        placeHolder: 'Where should “check messages” go when you reply in VS Code?' });
      if (!pick) { return; }
      try {
        await bridge.call('/bridge/hark/link', { session: session.trim(), conversation: pick.id, title: pick.title, enabled: true, test: true }, 40_000);
        vscode.window.showInformationMessage(`Hark: linked to “${pick.title}”. Your replies here now nudge Hark there.`);
        chat.pushState();
      } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
    }),
    vscode.commands.registerCommand('harkmcp.toggleHarkNotify', async () => {
      const st: any = await server.status();
      const link = st?.hark_link;
      if (!link?.linked) { return vscode.commands.executeCommand('harkmcp.linkHark'); }
      try {
        await bridge.call('/bridge/hark/link', { enabled: !link.enabled });
        vscode.window.showInformationMessage(`Hark: chat notifications ${link.enabled ? 'off' : 'on'}.`);
        chat.pushState();
      } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
    }),
    vscode.commands.registerCommand('harkmcp.connect', () => vscode.commands.executeCommand('harkmcp.copySetup')),
    vscode.commands.registerCommand('harkmcp.rotateToken', async () => {
      const ok = await vscode.window.showWarningMessage('Issue a new token?', { modal: true,
        detail: 'Hark stops working until you give it the new token.' }, 'New token');
      if (ok !== 'New token') { return; }
      try {
        await server.run(['rotate-token']);
        await server.restart();
        const c = await connection();
        if (c) { await copy(c.token, 'New token copied — give it to Hark'); }
      } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
    }),
    vscode.workspace.onDidChangeConfiguration(async e => {
      if (e.affectsConfiguration('harkmcp.confirmCommands')) { void bridge.hello().catch(() => undefined); }
      if (e.affectsConfiguration('harkmcp.tunnel') && cfg().get<string>('tunnel') === 'ngrok' && !(readConfig() as any)?.ngrok_authtoken) {
        void vscode.commands.executeCommand('harkmcp.setupNgrok');
        return;
      }
      const restartKeys = ['port', 'tunnel', 'tunnelName', 'publicUrl', 'readOnly', 'allowInputControl', 'allowScreenshots', 'allowedFolders', 'serverPath'];
      if (restartKeys.some(k => e.affectsConfiguration(`harkmcp.${k}`)) && bridge.connected) {
        const p = await vscode.window.showInformationMessage('Hark: restart the server to apply the new settings?', 'Restart');
        if (p) { await server.restart(); }
      }
    }),
  );

  bridge.start();
  paint();
  if (cfg().get<boolean>('autoStart')) { void server.start(); }

  if (!ctx.globalState.get('welcomed.v2')) {
    await ctx.globalState.update('welcomed.v2', true);
    chat.reveal();
  }
}

export function deactivate(): void { /* harkmcp keeps running in the background on purpose */ }
