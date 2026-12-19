// A visible "Hark" terminal: shows each command Hark sends and streams its output live.
import * as cp from 'child_process';
import * as vscode from 'vscode';

export interface TerminalRequest { command: string; shell: string; cwd: string; timeout: number }
export interface TerminalResult { exit_code: number | null; output: string; seconds: number; timed_out?: boolean; denied?: boolean }

const C = { dim: '\x1b[2m', cyan: '\x1b[36m', green: '\x1b[32m', red: '\x1b[31m', yellow: '\x1b[33m', reset: '\x1b[0m' };

function argv(command: string, shell: string): [string, string[]] {
  const s = shell === 'auto' ? (process.platform === 'win32' ? 'powershell' : 'bash') : shell;
  switch (s) {
    case 'powershell': return ['powershell.exe', ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-Command',
      // UTF-8 output so non-English text survives
      `[Console]::OutputEncoding=[Text.Encoding]::UTF8; ${command}`]];
    case 'cmd': return ['cmd.exe', ['/d', '/s', '/c', command]];
    case 'sh': return ['/bin/sh', ['-c', command]];
    default: return [process.platform === 'win32' ? 'bash.exe' : 'bash', ['-lc', command]];
  }
}

export class HarkTerminal implements vscode.Disposable {
  private terminal: vscode.Terminal | undefined;
  private writer = new vscode.EventEmitter<string>();
  private current: cp.ChildProcess | undefined;
  private queue: Promise<unknown> = Promise.resolve();

  private ensure(): void {
    if (this.terminal && this.terminal.exitStatus === undefined) { return; }
    const pty: vscode.Pseudoterminal = {
      onDidWrite: this.writer.event,
      open: () => this.writer.fire(`${C.dim}Commands from Hark run here. Ctrl+C stops the running one.${C.reset}\r\n`),
      close: () => { this.current?.kill(); this.terminal = undefined; },
      handleInput: data => {
        if (data === '\x03' && this.current) {
          this.current.kill();
          this.writer.fire(`${C.yellow}^C stopped by you${C.reset}\r\n`);
        }
      },
    };
    this.terminal = vscode.window.createTerminal({ name: 'Hark', pty, iconPath: new vscode.ThemeIcon('radio-tower') });
  }

  /** Commands run one at a time, in order. */
  run(req: TerminalRequest): Promise<TerminalResult> {
    const next = this.queue.then(() => this.exec(req));
    this.queue = next.catch(() => undefined);
    return next;
  }

  private async exec(req: TerminalRequest): Promise<TerminalResult> {
    const cfg = vscode.workspace.getConfiguration('harkmcp');
    this.ensure();
    this.terminal!.show(true);
    if (cfg.get<boolean>('confirmCommands')) {
      const pick = await vscode.window.showWarningMessage(
        `Hark wants to run:\n\n${req.command}\n\nin ${req.cwd}`, { modal: true }, 'Run');
      if (pick !== 'Run') {
        this.writer.fire(`${C.red}✗ declined:${C.reset} ${req.command}\r\n`);
        return { exit_code: null, output: '', seconds: 0, denied: true };
      }
    }
    const started = Date.now();
    this.writer.fire(`\r\n${C.cyan}Hark ▸${C.reset} ${C.dim}${req.cwd}${C.reset}\r\n${C.cyan}$${C.reset} ${req.command.replace(/\n/g, '\r\n  ')}\r\n`);
    return new Promise(resolve => {
      const [exe, args] = argv(req.command, req.shell);
      let output = '';
      let timedOut = false;
      const child = cp.spawn(exe, args, { cwd: req.cwd, windowsHide: true, env: { ...process.env, FORCE_COLOR: '1' } });
      this.current = child;
      const onData = (d: Buffer) => {
        const s = d.toString('utf8');
        output += s;
        if (output.length > 2_000_000) { output = output.slice(-1_000_000); }
        this.writer.fire(s.replace(/\r?\n/g, '\r\n'));
      };
      child.stdout?.on('data', onData);
      child.stderr?.on('data', onData);
      const timer = setTimeout(() => { timedOut = true; child.kill(); }, Math.max(1, req.timeout) * 1000);
      let done = false;
      const finish = (code: number | null, err?: Error) => {
        if (done) { return; }
        done = true;
        clearTimeout(timer);
        if (this.current === child) { this.current = undefined; }
        if (err) { output += `\n${err.message}`; this.writer.fire(`${C.red}${err.message}${C.reset}\r\n`); }
        const secs = (Date.now() - started) / 1000;
        const mark = timedOut ? `${C.yellow}⏱ timed out` : code === 0 ? `${C.green}✓ exit 0` : `${C.red}✗ exit ${code}`;
        this.writer.fire(`${mark}${C.reset} ${C.dim}(${secs.toFixed(1)}s)${C.reset}\r\n`);
        resolve({ exit_code: code, output, seconds: Math.round(secs * 100) / 100, timed_out: timedOut });
      };
      child.on('error', e => finish(null, e));
      child.on('close', code => finish(code));
    });
  }

  dispose(): void { this.current?.kill(); this.terminal?.dispose(); this.writer.dispose(); }
}
