// Talks to the local harkmcp server: chat events in, replies out, and work requests from Hark.
import * as fs from 'fs';
import * as path from 'path';
import * as vscode from 'vscode';
import { readConfig } from './server';
import { HarkTerminal } from './terminal';

export interface ChatEvent {
  seq: number; id: string; t: string;
  role: 'hark' | 'user' | 'command' | 'activity' | 'system';
  text: string; kind?: string; status?: string; exit_code?: number | null;
  output?: string; cwd?: string; seconds?: number; ok?: boolean; url?: string;
}

export class Bridge implements vscode.Disposable {
  private stopped = false;
  private cursor = 0;
  private epoch = '';
  connected = false;
  private readonly events = new vscode.EventEmitter<{ events: ChatEvent[]; reset: boolean }>();
  readonly onEvents = this.events.event;
  private readonly conn = new vscode.EventEmitter<boolean>();
  readonly onConnection = this.conn.event;

  constructor(private readonly port: () => number, private readonly terminal: HarkTerminal,
              private readonly version: string) {}

  private headers(): Record<string, string> {
    return { 'x-harkmcp-bridge': readConfig()?.bridge_key || '', 'content-type': 'application/json' };
  }

  private url(p: string): string { return `http://127.0.0.1:${this.port()}${p}`; }

  async call<T = any>(p: string, body?: unknown, timeoutMs = 10_000): Promise<T> {
    const r = await fetch(this.url(p), {
      method: body === undefined ? 'GET' : 'POST', headers: this.headers(),
      body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(timeoutMs),
    });
    if (!r.ok) { throw new Error(`${p}: HTTP ${r.status}`); }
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

  private async eventLoop(): Promise<void> {
    while (!this.stopped) {
      try {
        await this.call('/bridge/hello', { vscode: vscode.version, extension: this.version,
          show_terminal: vscode.workspace.getConfiguration('harkmcp').get<boolean>('showTerminal') ?? false,
          confirm_commands: vscode.workspace.getConfiguration('harkmcp').get<boolean>('confirmCommands') ?? false,
          workspace: vscode.workspace.workspaceFolders?.map(f => f.uri.fsPath) ?? [] });
        this.setConnected(true);
        while (!this.stopped) {
          const r = await this.call<{ events: ChatEvent[]; cursor: number; epoch: string; reset: boolean }>(
            `/bridge/events?after=${this.cursor}&epoch=${this.epoch}`, undefined, 35_000);
          const reset = r.reset || r.epoch !== this.epoch;
          this.cursor = r.cursor;
          this.epoch = r.epoch;
          if (r.events.length || reset) { this.events.fire({ events: r.events, reset }); }
        }
      } catch {
        this.setConnected(false);
        await new Promise(res => setTimeout(res, 2000));
      }
    }
  }

  private async requestLoop(): Promise<void> {
    while (!this.stopped) {
      try {
        const r = await this.call<{ requests: any[] }>('/bridge/requests', undefined, 35_000);
        for (const req of r.requests) {
          void this.handle(req).then(
            result => this.call('/bridge/result', { id: req.id, result }),
            err => this.call('/bridge/result', { id: req.id, result: { error: String(err?.message || err) } }));
        }
      } catch {
        await new Promise(res => setTimeout(res, 2000));
      }
    }
  }

  /** Re-send settings the server cares about (showTerminal, confirmCommands). */
  async hello(): Promise<void> {
    const c = vscode.workspace.getConfiguration('harkmcp');
    await this.call('/bridge/hello', { vscode: vscode.version, extension: this.version,
      show_terminal: c.get<boolean>('showTerminal') ?? false, confirm_commands: c.get<boolean>('confirmCommands') ?? false,
      workspace: vscode.workspace.workspaceFolders?.map(f => f.uri.fsPath) ?? [] });
  }

  async reply(text: string): Promise<void> { await this.call('/bridge/reply', { text }); }
  async newConversation(): Promise<void> { await this.call('/bridge/new', {}); }
  async history(): Promise<{ name: string; preview: string }[]> {
    return (await this.call<{ conversations: { name: string; preview: string }[] }>('/bridge/conversations')).conversations;
  }
  async conversation(name: string): Promise<ChatEvent[]> {
    return (await this.call<{ events: ChatEvent[] }>(`/bridge/conversation?name=${encodeURIComponent(name)}`)).events;
  }

  // ---------- requests from Hark ----------
  private async handle(req: any): Promise<unknown> {
    switch (req.kind) {
      case 'terminal': return this.terminal.run(req);
      case 'confirm': {
        const pick = await vscode.window.showWarningMessage(
          `Hark wants to run:\n\n${req.command}\n\nin ${req.cwd}`, { modal: true }, 'Run');
        return { approved: pick === 'Run' };
      }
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

  dispose(): void { this.stopped = true; this.events.dispose(); this.conn.dispose(); }
}

function editorState() {
  const ed = vscode.window.activeTextEditor;
  const tabs = vscode.window.tabGroups.all.flatMap(g => g.tabs)
    .map(t => (t.input as any)?.uri?.fsPath).filter(Boolean);
  const diags = vscode.languages.getDiagnostics();
  let errors = 0, warnings = 0;
  for (const [, ds] of diags) {
    for (const d of ds) {
      if (d.severity === vscode.DiagnosticSeverity.Error) { errors++; }
      else if (d.severity === vscode.DiagnosticSeverity.Warning) { warnings++; }
    }
  }
  return {
    workspace_folders: vscode.workspace.workspaceFolders?.map(f => f.uri.fsPath) ?? [],
    active_file: ed?.document.uri.fsPath ?? null,
    language: ed?.document.languageId ?? null,
    unsaved: ed?.document.isDirty ?? false,
    cursor: ed ? { line: ed.selection.active.line + 1, column: ed.selection.active.character + 1 } : null,
    selection: ed && !ed.selection.isEmpty ? ed.document.getText(ed.selection).slice(0, 20000) : '',
    open_tabs: tabs,
    problems: { errors, warnings },
  };
}

function diagnostics(file?: string) {
  const sev = ['error', 'warning', 'info', 'hint'];
  const pick = file ? [[vscode.Uri.file(file), vscode.languages.getDiagnostics(vscode.Uri.file(file))] as const]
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

/** Show Hark's proposed file in a diff and let the user accept or reject it. */
async function showDiff(file: string, newContent: string, title?: string) {
  const proposed = vscode.Uri.parse(`untitled:${path.basename(file)} (Hark's proposal)`);
  const doc = await vscode.workspace.openTextDocument(proposed);
  const edit = new vscode.WorkspaceEdit();
  edit.insert(proposed, new vscode.Position(0, 0), newContent);
  await vscode.workspace.applyEdit(edit);
  const left = fs.existsSync(file) ? vscode.Uri.file(file) : vscode.Uri.parse('untitled:empty');
  await vscode.commands.executeCommand('vscode.diff', left, doc.uri, title || `Hark: changes to ${path.basename(file)}`);
  const pick = await vscode.window.showInformationMessage(
    `Hark proposes changes to ${path.basename(file)}.`, { modal: false }, 'Accept', 'Reject');
  const final = doc.getText();  // the user may have tweaked the proposal
  await vscode.commands.executeCommand('workbench.action.revertAndCloseActiveEditor');
  if (pick === 'Accept') {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, final, 'utf8');
    return { accepted: true, edited_by_user: final !== newContent };
  }
  return { accepted: false };
}
