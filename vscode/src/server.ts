// Finds harkmcp.exe, starts it in the background (it keeps running when VS Code closes),
// stops and restarts it, and reads its status.
import * as cp from 'child_process';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import * as vscode from 'vscode';

export const HOME = process.env.HARKMCP_HOME || path.join(os.homedir(), '.harkmcp');

export interface HarkConfig { token: string; bridge_key: string; port: number }
export interface HarkStatus {
  version: string; pid: number; port: number; url: string;
  tunnel: 'starting' | 'online' | 'reconnecting' | 'off' | 'error'; tunnel_error?: string;
  started: string; executable: string; read_only: boolean;
  hark_link?: { linked: boolean; enabled: boolean; conversation?: string; conversation_title?: string; last_sent?: string; error?: string };
}

export function readConfig(): HarkConfig | undefined {
  try { return JSON.parse(fs.readFileSync(path.join(HOME, 'config.json'), 'utf8')); } catch { return undefined; }
}

const exeName = process.platform === 'win32' ? 'harkmcp.exe' : 'harkmcp';

export class ServerManager implements vscode.Disposable {
  readonly log = vscode.window.createOutputChannel('Hark MCP', { log: true });

  constructor(private readonly ctx: vscode.ExtensionContext) {}

  private cfg() { return vscode.workspace.getConfiguration('harkmcp'); }
  port(): number { return this.cfg().get<number>('port') || readConfig()?.port || 8765; }

  /** harkmcp.exe: the harkmcp.serverPath setting, then the one inside this extension, then PATH. */
  executable(): string | undefined {
    const custom = this.cfg().get<string>('serverPath');
    if (custom) { return fs.existsSync(custom) ? custom : undefined; }
    const bundled = path.join(this.ctx.extensionPath, 'bin', exeName);
    if (fs.existsSync(bundled)) { return bundled; }
    for (const dir of (process.env.PATH || '').split(path.delimiter)) {
      const p = path.join(dir, exeName);
      if (fs.existsSync(p)) { return p; }
    }
    return undefined;
  }

  async status(): Promise<HarkStatus | undefined> {
    const key = readConfig()?.bridge_key;
    if (!key) { return undefined; }
    try {
      const r = await fetch(`http://127.0.0.1:${this.port()}/bridge/status`,
        { headers: { 'x-harkmcp-bridge': key }, signal: AbortSignal.timeout(2000) });
      return r.ok ? await r.json() as HarkStatus : undefined;
    } catch { return undefined; }
  }

  private args(): string[] {
    const c = this.cfg();
    const a = ['run', '--background', '--port', String(this.port())];
    const tunnel = c.get<string>('tunnel');
    if (tunnel === 'none') { a.push('--no-tunnel'); }
    if (tunnel === 'ngrok') { a.push('--tunnel', 'ngrok'); }
    if (tunnel === 'cloudflare-quick') { a.push('--tunnel', 'quick'); }
    const proto = c.get<string>('tunnelProtocol');
    if (proto && proto !== 'automatic') { a.push('--tunnel-protocol', proto); }
    if (tunnel === 'cloudflare-named' && c.get<string>('tunnelName')) { a.push('--tunnel-name', c.get<string>('tunnelName')!); }
    if (c.get<string>('publicUrl')) { a.push('--public-url', c.get<string>('publicUrl')!); }
    if (c.get<boolean>('readOnly')) { a.push('--read-only'); }
    if (!c.get<boolean>('allowInputControl')) { a.push('--no-input'); }
    if (!c.get<boolean>('allowScreenshots')) { a.push('--no-screenshots'); }
    for (const f of c.get<string[]>('allowedFolders') || []) { a.push('--root', f); }
    return a;
  }

  /** Start harkmcp if it isn't running. Resolves once it answers (or fails). */
  async start(): Promise<boolean> {
    const running = await this.status();
    const mine = (this.ctx.extension.packageJSON as { version: string }).version;
    if (running && running.version === mine) { return true; }
    if (running) {
      // An older harkmcp from a previous install is still running: replace it.
      this.log.info(`harkmcp ${running.version} is running; replacing it with ${mine}`);
      await this.stop();
    }
    const exe = this.executable();
    if (!exe) {
      const pick = await vscode.window.showErrorMessage(
        `Hark: ${exeName} wasn't found. It ships inside the Windows build of this extension; elsewhere set "harkmcp.serverPath".`,
        'Open settings');
      if (pick) { void vscode.commands.executeCommand('workbench.action.openSettings', 'harkmcp.serverPath'); }
      return false;
    }
    const args = this.args();
    this.log.info(`starting ${exe} ${args.join(' ')}`);
    try {
      const child = cp.spawn(exe, args, { detached: true, stdio: 'ignore', windowsHide: true });
      child.on('error', e => this.log.error(`could not start harkmcp: ${e.message}`));
      child.unref();
    } catch (e: any) {
      this.log.error(`could not start harkmcp: ${e.message}`);
      return false;
    }
    for (let i = 0; i < 40; i++) {
      await new Promise(r => setTimeout(r, 250));
      if (await this.status()) { this.log.info('harkmcp is up'); return true; }
    }
    this.log.error(`harkmcp did not answer on port ${this.port()}. See ${path.join(HOME, 'server.log')}`);
    vscode.window.showErrorMessage('Hark: the server did not start.', 'Show log')
      .then(p => p && this.showServerLog());
    return false;
  }

  async stop(): Promise<void> {
    const key = readConfig()?.bridge_key;
    try {
      await fetch(`http://127.0.0.1:${this.port()}/bridge/stop`,
        { method: 'POST', headers: { 'x-harkmcp-bridge': key || '' }, signal: AbortSignal.timeout(2000) });
    } catch { /* not running */ }
    for (let i = 0; i < 20 && await this.status(); i++) { await new Promise(r => setTimeout(r, 200)); }
  }

  async restart(): Promise<boolean> { await this.stop(); return this.start(); }

  async run(args: string[]): Promise<string> {
    const exe = this.executable();
    if (!exe) { throw new Error(`${exeName} not found`); }
    return new Promise((resolve, reject) => cp.execFile(exe, args, { windowsHide: true },
      (err, out, errOut) => err ? reject(new Error(errOut || err.message)) : resolve(out.trim())));
  }

  showServerLog(): void {
    const p = path.join(HOME, 'server.log');
    if (fs.existsSync(p)) { void vscode.window.showTextDocument(vscode.Uri.file(p), { preview: true }); }
    else { this.log.show(); }
  }

  dispose(): void { this.log.dispose(); }
}
