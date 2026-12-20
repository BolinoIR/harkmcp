// Talks to the local harkmcp server: chat events in, replies out, and requests Hark makes of VS Code.
import * as fs from 'fs';
import * as path from 'path';
import * as vscode from 'vscode';
import { HarkStatus, readConfig } from './server';

/** A file to attach: a path on this PC, or pasted data (base64 / data URL). */
export interface OutgoingFile { name: string; path?: string; data?: string; mime?: string }

export interface ChatEvent {
  seq: number; seq_updated?: number; id: string; t: string;
  role: 'hark' | 'user' | 'command' | 'activity' | 'system' | 'image';
  text: string; kind?: string; status?: string; exit_code?: number | null;
  output?: string; cwd?: string; seconds?: number; ok?: boolean; media?: string; shell?: string;
  read_by_hark?: boolean; tool?: string;
  files?: { id: string; name: string; size: number; mime?: string; media: string; from?: string }[];
}

export interface Snapshot { events: ChatEvent[]; reset: boolean; waiting: boolean; status?: HarkStatus }

export class Bridge implements vscode.Disposable {
  private stopped = false;
  private cursor = 0;
  private epoch = '';
  connected = false;
  status: HarkStatus | undefined;
  waiting = false;
  private readonly changed = new vscode.EventEmitter<Snapshot>();
  readonly onChange = this.changed.event;
  private readonly conn = new vscode.EventEmitter<boolean>();
  readonly onConnection = this.conn.event;
  private readonly mirror = new Map<string, number>(); // command event id -> output chars already mirrored
  private terminal: vscode.Terminal | undefined;
  private termWrite = new vscode.EventEmitter<string>();

  constructor(private readonly port: () => number, private readonly version: string,
              private readonly log: vscode.LogOutputChannel) {}

  private headers(): Record<string, string> {
    return { 'x-harkmcp-bridge': readConfig()?.bridge_key || '', 'content-type': 'application/json' };
  }

  async call<T = any>(p: string, body?: unknown, timeoutMs = 10_000, extra?: Record<string, string>): Promise<T> {
    let r: Response;
    try {
      r = await fetch(`http://127.0.0.1:${this.port()}${p}`, {
        method: body === undefined ? 'GET' : 'POST', headers: { ...this.headers(), ...(extra || {}) },
        body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(timeoutMs),
      });
    } catch (e: any) {
      if (e?.name === 'TimeoutError' || e?.name === 'AbortError') { throw e; }
      // Nothing listening yet (the server is still starting) or it just stopped.
      throw Object.assign(new Error('the harkmcp server isn\'t reachable yet'), { offline: true });
    }
    if (!r.ok) {
      let msg = `HTTP ${r.status}`;
      try { const j: any = await r.json(); if (j?.error) { msg = j.error; } } catch { /* not json */ }
      throw new Error(msg);
    }
    return r.json() as Promise<T>;
  }

  private setConnected(v: boolean) {
    if (v !== this.connected) { this.connected = v; this.conn.fire(v); }
  }

  start(): void {
    this.stopped = false;
    void this.eventLoop();
    void this.requestLoop();
  }

  async hello(): Promise<void> {
    const c = vscode.workspace.getConfiguration('harkmcp');
    await this.call('/bridge/hello', {
      vscode: vscode.version, extension: this.version,
      confirm_commands: c.get<boolean>('confirmCommands') ?? false,
      workspace: vscode.workspace.workspaceFolders?.map(f => f.uri.fsPath) ?? [],
    });
  }

  private async eventLoop(): Promise<void> {
    let quiet = 0;
    while (!this.stopped) {
      try {
        await this.hello();
        this.setConnected(true);
        quiet = 0;
        while (!this.stopped) {
          const r = await this.call<{ events: ChatEvent[]; cursor: number; epoch: string; reset: boolean;
            hark_waiting: boolean; status: HarkStatus }>(`/bridge/events?after=${this.cursor}&epoch=${this.epoch}`, undefined, 35_000);
          const reset = r.reset || r.epoch !== this.epoch;
          this.cursor = r.cursor;
          this.epoch = r.epoch;
          this.status = r.status;
          this.waiting = r.hark_waiting;
          this.mirrorOutput(r.events);
          this.changed.fire({ events: r.events, reset, waiting: r.hark_waiting, status: r.status });
        }
      } catch (e: any) {
        if (this.connected) { this.log.warn(`lost the harkmcp server: ${e.message}`); }
        this.setConnected(false);
        this.status = undefined;
        await new Promise(res => setTimeout(res, Math.min(5000, 1000 + 500 * quiet++)));
      }
    }
  }

  private async requestLoop(): Promise<void> {
    while (!this.stopped) {
      try {
        const r = await this.call<{ requests: any[] }>('/bridge/requests', undefined, 35_000);
        for (const req of r.requests) {
          void this.handle(req).then(
            result => this.call('/bridge/result', { id: req.id, result: result ?? {} }),
            err => this.call('/bridge/result', { id: req.id, result: { error: String(err?.message || err) } }));
        }
      } catch {
        await new Promise(res => setTimeout(res, 2000));
      }
    }
  }

  reply(text: string, files?: OutgoingFile[], ide?: unknown) { return this.call('/bridge/reply', { text, files: files || [], ide: ide ?? null }, 120_000); }
  newConversation() { return this.call('/bridge/new', {}); }
  /** Makes an earlier conversation the live one again; the current one goes into the history. */
  resume(name: string) { return this.call('/bridge/resume', { name }); }
  async history(): Promise<{ name: string; started: string; preview: string; messages: number }[]> {
    return (await this.call<{ conversations: any[] }>('/bridge/conversations')).conversations;
  }
  async conversation(name: string): Promise<ChatEvent[]> {
    return (await this.call<{ events: ChatEvent[] }>(`/bridge/conversation?name=${encodeURIComponent(name)}`)).events;
  }
  async connection(): Promise<{ url: string; token: string }> { return this.call('/bridge/connection'); }

  /** Screenshots as data: URLs for the webview (it can't call the server itself). */
  async media(name: string): Promise<string> {
    const r = await fetch(`http://127.0.0.1:${this.port()}/bridge/media/${encodeURIComponent(name)}`,
      { headers: this.headers(), signal: AbortSignal.timeout(10_000) });
    if (!r.ok) { throw new Error(`HTTP ${r.status}`); }
    return 'data:image/jpeg;base64,' + Buffer.from(await r.arrayBuffer()).toString('base64');
  }

  // ---------- requests from Hark ----------
  private async handle(req: any): Promise<unknown> {
    switch (req.kind) {
      case 'confirm': {
        const pick = await vscode.window.showWarningMessage(`Hark wants to run a command`,
          { modal: true, detail: `${req.command}\n\nin ${req.cwd}` }, 'Run');
        return { approved: pick === 'Run' };
      }
      case 'terminal_mirror':
        this.ensureTerminal();
        this.mirror.set(req.event_id, 0);
        this.termWrite.fire(`\r\n\x1b[36mHark ▸\x1b[0m \x1b[2m${req.cwd}\x1b[0m\r\n\x1b[36m$\x1b[0m ${req.command}\r\n`);
        return { ok: true };
      case 'editor_state': return editorState();
      case 'diagnostics': return diagnostics(req.path);
      case 'open_file': {
        const doc = await vscode.workspace.openTextDocument(req.path);
        const ed = await vscode.window.showTextDocument(doc, { preview: false });
        if (req.line) {
          const pos = new vscode.Position(Math.max(0, req.line - 1), Math.max(0, (req.column || 1) - 1));
          ed.selection = new vscode.Selection(pos, pos);
          ed.revealRange(new vscode.Range(pos, pos), vscode.TextEditorRevealType.InCenter);
        }
        return { opened: req.path };
      }
      case 'show_diff': return showDiff(req.path, req.new_content, req.title);
      default: throw new Error(`unknown request ${req.kind}`);
    }
  }

  private ensureTerminal() {
    if (this.terminal && this.terminal.exitStatus === undefined) { this.terminal.show(true); return; }
    const pty: vscode.Pseudoterminal = {
      onDidWrite: this.termWrite.event,
      open: () => this.termWrite.fire('\x1b[2mHark mirrors commands here when it asks to. They run headless in harkmcp.\x1b[0m\r\n'),
      close: () => { this.terminal = undefined; },
    };
    this.terminal = vscode.window.createTerminal({ name: 'Hark', pty, iconPath: new vscode.ThemeIcon('radio-tower') });
    this.terminal.show(true);
  }

  private mirrorOutput(events: ChatEvent[]) {
    for (const e of events) {
      const done = this.mirror.get(e.id);
      if (done === undefined) { continue; }
      const out = e.output || '';
      if (out.length > done) { this.termWrite.fire(out.slice(done).replace(/\r?\n/g, '\r\n')); }
      this.mirror.set(e.id, out.length);
      if (e.status && e.status !== 'running') {
        const mark = e.status === 'done' && e.exit_code === 0 ? '\x1b[32m✓ exit 0' : `\x1b[31m✗ ${e.status} ${e.exit_code ?? ''}`;
        this.termWrite.fire(`${mark}\x1b[0m \x1b[2m(${e.seconds ?? 0}s)\x1b[0m\r\n`);
        this.mirror.delete(e.id);
      }
    }
  }

  dispose(): void { this.stopped = true; this.changed.dispose(); this.conn.dispose(); this.terminal?.dispose(); }
}

function editorState() {
  const ed = vscode.window.activeTextEditor;
  const tabs = vscode.window.tabGroups.all.flatMap(g => g.tabs)
    .map(t => (t.input as any)?.uri?.fsPath).filter(Boolean);
  let errors = 0, warnings = 0;
  for (const [, ds] of vscode.languages.getDiagnostics()) {
    for (const d of ds) {
      if (d.severity === vscode.DiagnosticSeverity.Error) { errors++; }
      else if (d.severity === vscode.DiagnosticSeverity.Warning) { warnings++; }
    }
  }
  return {
    workspace_folders: vscode.workspace.workspaceFolders?.map(f => f.uri.fsPath) ?? [],
    active_file: ed?.document.uri.fsPath ?? null,
    language: ed?.document.languageId ?? null,
    unsaved_changes: ed?.document.isDirty ?? false,
    cursor: ed ? { line: ed.selection.active.line + 1, column: ed.selection.active.character + 1 } : null,
    selection: ed && !ed.selection.isEmpty ? ed.document.getText(ed.selection).slice(0, 20000) : '',
    open_tabs: tabs,
    problems: { errors, warnings },
  };
}

function diagnostics(file?: string) {
  const sev = ['error', 'warning', 'info', 'hint'];
  const pick: ReadonlyArray<readonly [vscode.Uri, readonly vscode.Diagnostic[]]> = file
    ? [[vscode.Uri.file(file), vscode.languages.getDiagnostics(vscode.Uri.file(file))]]
    : vscode.languages.getDiagnostics();
  const out: any[] = [];
  for (const [uri, ds] of pick) {
    for (const d of ds) {
      out.push({ file: uri.fsPath, line: d.range.start.line + 1, column: d.range.start.character + 1,
        severity: sev[d.severity], message: d.message, source: d.source });
      if (out.length >= 500) { return { diagnostics: out, truncated: true }; }
    }
  }
  return { diagnostics: out, truncated: false };
}

/** Hark's proposal opens as a diff; the user can edit the right side, then Accept or Reject. */
async function showDiff(file: string, newContent: string, title?: string) {
  const proposalDir = path.join(require('os').tmpdir(), 'hark-proposals');
  fs.mkdirSync(proposalDir, { recursive: true });
  const proposal = path.join(proposalDir, `${Date.now()}-${path.basename(file)}`);
  fs.writeFileSync(proposal, newContent, 'utf8');
  let left = vscode.Uri.file(file);
  if (!fs.existsSync(file)) {
    const empty = path.join(proposalDir, `empty-${path.basename(file)}`);
    fs.writeFileSync(empty, '', 'utf8');
    left = vscode.Uri.file(empty);
  }
  const right = vscode.Uri.file(proposal);
  await vscode.commands.executeCommand('vscode.diff', left, right, `Hark ↔ ${path.basename(file)}${title ? ` — ${title}` : ''}`);
  const pick = await vscode.window.showInformationMessage(
    `Hark proposes changes to ${path.basename(file)}${title ? `: ${title}` : ''}`,
    { modal: false, detail: 'You can edit the right side before accepting.' }, 'Accept', 'Reject');
  const doc = vscode.workspace.textDocuments.find(d => d.uri.fsPath === proposal);
  const final = doc ? doc.getText() : newContent;
  if (doc?.isDirty) { await doc.save(); }
  await vscode.commands.executeCommand('workbench.action.closeActiveEditor');
  try { fs.unlinkSync(proposal); } catch { /* fine */ }
  if (pick === 'Accept') {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, final, 'utf8');
    return { accepted: true, edited_by_user: final !== newContent };
  }
  return { accepted: false };
}

/** An overview of the open workspace (never one file), sent with messages when the user turns workspace context on. */
export function ideContext() {
  const folders = vscode.workspace.workspaceFolders ?? [];
  if (!folders.length) { return undefined; }
  const rel = (p: string) => vscode.workspace.asRelativePath(p, folders.length > 1);
  const tabs = [...new Set(vscode.window.tabGroups.all.flatMap(g => g.tabs)
    .map(t => (t.input as any)?.uri).filter((u: any) => u?.scheme === 'file' && vscode.workspace.getWorkspaceFolder(u))
    .map((u: any) => rel(u.fsPath)))].slice(0, 20);
  let errors = 0, warnings = 0;
  const problems: string[] = [];
  for (const [uri, ds] of vscode.languages.getDiagnostics()) {
    if (!vscode.workspace.getWorkspaceFolder(uri)) { continue; }
    for (const d of ds) {
      if (d.severity === vscode.DiagnosticSeverity.Error) {
        errors++;
        if (problems.length < 5) { problems.push(`${rel(uri.fsPath)}:${d.range.start.line + 1} ${d.message.split('\n')[0]}`); }
      } else if (d.severity === vscode.DiagnosticSeverity.Warning) { warnings++; }
    }
  }
  let branch = '';
  const changes: string[] = [];
  try {
    const git = vscode.extensions.getExtension('vscode.git')?.exports?.getAPI?.(1);
    for (const repo of git?.repositories ?? []) {
      if (!branch) { branch = repo.state?.HEAD?.name ?? ''; }
      for (const c of [...(repo.state?.indexChanges ?? []), ...(repo.state?.workingTreeChanges ?? [])]) {
        const r = rel(c.uri.fsPath);
        if (!changes.includes(r)) { changes.push(r); }
      }
    }
  } catch { /* git extension not ready */ }
  return {
    name: vscode.workspace.name ?? folders[0].name,
    workspace_folders: folders.map(f => f.uri.fsPath),
    git_branch: branch, changed_files: changes.slice(0, 15), changed_count: changes.length,
    open_tabs: tabs, errors, warnings, problems,
  };
}
