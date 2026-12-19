// Finds, downloads, starts and stops the harkmcp executable.
import * as cp from 'child_process';
import * as fs from 'fs';
import * as https from 'https';
import * as os from 'os';
import * as path from 'path';
import * as vscode from 'vscode';

export const HOME = process.env.HARKMCP_HOME || path.join(os.homedir(), '.harkmcp');
const RELEASES = 'https://github.com/BolinoIR/harkmcp/releases/latest/download/';

export interface HarkConfig { token: string; bridge_key: string; port: number }
export interface HarkStatus { url: string; port: number; pid: number; version: string }

export function readConfig(): HarkConfig | undefined {
  try { return JSON.parse(fs.readFileSync(path.join(HOME, 'config.json'), 'utf8')); } catch { return undefined; }
}

export function readStatus(): HarkStatus | undefined {
  try { return JSON.parse(fs.readFileSync(path.join(HOME, 'status.json'), 'utf8')); } catch { return undefined; }
}

export function platformAsset(): string {
  const arch = process.arch === 'arm64' ? 'arm64' : 'x64';
  if (process.platform === 'win32') { return `harkmcp-win32-${arch}.exe`; }
  if (process.platform === 'darwin') { return `harkmcp-darwin-${arch}`; }
  return `harkmcp-linux-${arch}`;
}

function onPath(name: string): string | undefined {
  const exts = process.platform === 'win32' ? ['.exe', '.cmd', ''] : [''];
  for (const dir of (process.env.PATH || '').split(path.delimiter)) {
    for (const ext of exts) {
      const p = path.join(dir, name + ext);
      if (fs.existsSync(p)) { return p; }
    }
  }
  return undefined;
}

function download(url: string, dest: string, redirects = 5): Promise<void> {
  return new Promise((resolve, reject) => {
    https.get(url, { headers: { 'User-Agent': 'harkmcp-vscode' } }, res => {
      if (res.statusCode && res.statusCode >= 300 && res.statusCode < 400 && res.headers.location && redirects > 0) {
        res.resume();
        download(res.headers.location, dest, redirects - 1).then(resolve, reject);
        return;
      }
      if (res.statusCode !== 200) { reject(new Error(`download failed: HTTP ${res.statusCode}`)); res.resume(); return; }
      const tmp = dest + '.part';
      const file = fs.createWriteStream(tmp);
      res.pipe(file);
      file.on('finish', () => file.close(() => { fs.renameSync(tmp, dest); resolve(); }));
      file.on('error', reject);
    }).on('error', reject);
  });
}

export class ServerManager implements vscode.Disposable {
  private proc: cp.ChildProcess | undefined;
  readonly log = vscode.window.createOutputChannel('Hark MCP');
  private readonly changed = new vscode.EventEmitter<void>();
  readonly onDidChange = this.changed.event;

  constructor(private readonly ctx: vscode.ExtensionContext) {}

  get running(): boolean { return !!this.proc && this.proc.exitCode === null; }

  /** Locate the server: setting, bundled runtime, PATH, previously downloaded, else download. */
  async resolveExecutable(): Promise<{ cmd: string; pre: string[] }> {
    const cfg = vscode.workspace.getConfiguration('harkmcp');
    const custom = cfg.get<string>('serverPath');
    if (custom) { return { cmd: custom, pre: [] }; }
    // Portable runtime shipped in the extension: bin/<platform>-<arch>/python/python(.exe) -m harkmcp
    const target = `${process.platform}-${process.arch === 'arm64' ? 'arm64' : 'x64'}`;
    const rt = path.join(this.ctx.extensionPath, 'bin', target);
    const py = path.join(rt, 'python', process.platform === 'win32' ? 'python.exe' : path.join('bin', 'python3'));
    if (fs.existsSync(py)) { return { cmd: py, pre: ['-m', 'harkmcp'] }; }
    const asset = platformAsset();
    const bundled = path.join(this.ctx.extensionPath, 'bin', asset);
    if (fs.existsSync(bundled)) { return { cmd: bundled, pre: [] }; }
    const found = onPath('harkmcp');
    if (found) { return { cmd: found, pre: [] }; }
    const store = this.ctx.globalStorageUri.fsPath;
    fs.mkdirSync(store, { recursive: true });
    const local = path.join(store, asset);
    if (!fs.existsSync(local)) {
      await vscode.window.withProgress(
        { location: vscode.ProgressLocation.Notification, title: `Hark: downloading ${asset}…` },
        () => download(RELEASES + asset, local));
      if (process.platform !== 'win32') { fs.chmodSync(local, 0o755); }
    }
    return { cmd: local, pre: [] };
  }

  async health(port: number): Promise<boolean> {
    try {
      const r = await fetch(`http://127.0.0.1:${port}/health`, { signal: AbortSignal.timeout(1500) });
      return r.ok;
    } catch { return false; }
  }

  async start(): Promise<void> {
    const cfg = vscode.workspace.getConfiguration('harkmcp');
    const port = cfg.get<number>('port') || 8765;
    if (this.running) { return; }
    if (await this.health(port)) {  // a server started elsewhere (terminal, another window)
      this.log.appendLine(`Using the harkmcp server already running on port ${port}.`);
      this.changed.fire();
      return;
    }
    let exe: { cmd: string; pre: string[] };
    try { exe = await this.resolveExecutable(); }
    catch (e: any) {
      vscode.window.showErrorMessage(`Hark: couldn't get the harkmcp executable (${e.message}). Set harkmcp.serverPath.`);
      return;
    }
    const args = [...exe.pre, 'run', '--port', String(port)];
    const tunnel = cfg.get<string>('tunnel');
    if (tunnel === 'none') { args.push('--no-tunnel'); }
    if (tunnel === 'cloudflare-named' && cfg.get<string>('tunnelName')) { args.push('--tunnel-name', cfg.get<string>('tunnelName')!); }
    if (cfg.get<string>('publicUrl')) { args.push('--public-url', cfg.get<string>('publicUrl')!); }
    if (cfg.get<boolean>('readOnly')) { args.push('--read-only'); }
    if (!cfg.get<boolean>('allowInputControl')) { args.push('--no-input'); }
    if (!cfg.get<boolean>('allowScreenshots')) { args.push('--no-screenshots'); }
    for (const f of cfg.get<string[]>('allowedFolders') || []) { args.push('--root', f); }

    this.log.appendLine(`> ${exe.cmd} ${args.join(' ')}`);
    const proc = cp.spawn(exe.cmd, args, { windowsHide: true, env: { ...process.env, PYTHONUNBUFFERED: '1', PYTHONIOENCODING: 'utf-8' } });
    this.proc = proc;
    proc.stdout?.on('data', d => this.log.append(d.toString().replace(/hark_[A-Za-z0-9_-]{20,}/g, 'hark_••••••')));
    proc.stderr?.on('data', d => this.log.append(d.toString()));
    proc.on('exit', code => {
      this.log.appendLine(`harkmcp exited (${code})`);
      if (this.proc === proc) { this.proc = undefined; }
      this.changed.fire();
    });
    for (let i = 0; i < 60; i++) {           // up to ~30 s for the tunnel
      if (await this.health(port) && readStatus()) { break; }
      await new Promise(r => setTimeout(r, 500));
    }
    this.changed.fire();
  }

  async stop(): Promise<void> {
    if (this.proc) {
      this.proc.kill();
      this.proc = undefined;
    } else {
      const st = readStatus();
      if (st?.pid) { try { process.kill(st.pid); } catch { /* already gone */ } }
    }
    this.changed.fire();
  }

  async runOnce(args: string[]): Promise<string> {
    const exe = await this.resolveExecutable();
    return new Promise((resolve, reject) => cp.execFile(exe.cmd, [...exe.pre, ...args], { windowsHide: true },
      (err, out) => err ? reject(err) : resolve(out.trim())));
  }

  dispose(): void { this.proc?.kill(); this.log.dispose(); this.changed.dispose(); }
}
