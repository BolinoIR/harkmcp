import * as vscode from 'vscode';
import { Bridge } from './bridge';

/** Usage meter for one account, as harkmcp reports it. */
export interface UsageMeter { used: number; limit: number; remaining_percent: number; resets_at?: string }

export interface HarkAccountInfo {
  id: string; label?: string; email?: string; name?: string; active: boolean;
  conversation?: string; conversation_title?: string;
  plan?: string; daily?: UsageMeter; monthly?: UsageMeter; checked?: string; error?: string;
}

export interface HarkLinkState {
  linked: boolean; enabled: boolean; accounts: number; text?: string; account?: string; email?: string;
  conversation?: string; conversation_title?: string; daily_left?: number; monthly_left?: number; plan?: string;
  last_sent?: string; error?: string;
}

export interface AccountsSnapshot { accounts: HarkAccountInfo[]; link: HarkLinkState | null }

const COOKIE_HELP = 'Open app.hark.com signed in → F12 → Application → Cookies → https://app.hark.com → copy the value of __Secure-hark.session_token';

function meterText(m?: UsageMeter): string { return m ? `${m.remaining_percent}% left` : ''; }

function resetText(m?: UsageMeter): string {
  if (!m?.resets_at) { return ''; }
  const d = new Date(m.resets_at);
  return isNaN(+d) ? '' : `resets ${d.toLocaleString([], { weekday: 'short', hour: 'numeric', minute: '2-digit' })}`;
}

/** Linked Hark accounts: add/remove/switch, notify chat, notifications on/off, message text. */
export class HarkAccounts {
  private snap: AccountsSnapshot = { accounts: [], link: null };
  private readonly changed = new vscode.EventEmitter<AccountsSnapshot>();
  readonly onChange = this.changed.event;
  private timer: NodeJS.Timeout | undefined;

  constructor(private readonly bridge: Bridge, private readonly ensureServer: () => Promise<boolean>) {
    this.timer = setInterval(() => { if (this.bridge.connected) { void this.load(); } }, 60_000);
    bridge.onConnection(c => c && void this.load());
    // Refresh usage when a live Hark activity card finishes.
    bridge.onChange(({ events }) => {
      if (events.some(e => (e as any).tool === 'hark_live' && e.status === 'done')) { setTimeout(() => void this.load(), 2500); }
    });
  }

  dispose() { if (this.timer) { clearInterval(this.timer); } }

  get state(): AccountsSnapshot { return this.snap; }

  async load(refresh = false): Promise<AccountsSnapshot> {
    try {
      this.snap = await this.bridge.call<AccountsSnapshot>(`/bridge/hark/accounts${refresh ? '?refresh=1' : ''}`, undefined, 45_000);
      this.changed.fire(this.snap);
    } catch { /* server older than 0.5 or not running */ }
    return this.snap;
  }

  private async ready(): Promise<boolean> {
    if (this.bridge.connected) { return true; }
    return this.ensureServer();
  }

  /** Add (or re-sign-in) an account from its session cookie. */
  async add(): Promise<HarkAccountInfo | undefined> {
    if (!(await this.ready())) { return; }
    const session = await vscode.window.showInputBox({
      title: 'Hark: add account', password: true, ignoreFocusOut: true, prompt: COOKIE_HELP,
      placeHolder: '__Secure-hark.session_token value',
      validateInput: v => v.trim().length < 16 ? 'Paste the whole cookie value' : undefined,
    });
    if (!session) { return; }
    try {
      const r = await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: 'Hark: checking the account…' },
        () => this.bridge.call<{ id: string; email: string; accounts: HarkAccountInfo[] }>('/bridge/hark/accounts/add', { session: session.trim() }, 45_000));
      await this.load();
      vscode.window.showInformationMessage(`Hark: added ${r.email || 'the account'}.`);
      return this.snap.accounts.find(a => a.id === r.id);
    } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
  }

  /** First-time setup: add an account, pick its chat, turn notifications on, send a test. */
  async link(): Promise<void> {
    await this.load();
    let acc = this.snap.accounts.find(a => a.active);
    if (!acc) { acc = await this.add(); if (!acc) { return; } }
    await this.pickChat(acc.id, true);
  }

  async pickChat(accountId?: string, test = false): Promise<void> {
    if (!(await this.ready())) { return; }
    await this.load();
    const acc = accountId ? this.snap.accounts.find(a => a.id === accountId) : this.snap.accounts.find(a => a.active);
    if (!acc) { await this.link(); return; }
    let convs: { id: string; title: string; kind: string }[] = [];
    try {
      const r = await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: 'Hark: reading your chats…' },
        () => this.bridge.call<{ conversations: typeof convs }>(`/bridge/hark/conversations?id=${encodeURIComponent(acc.id)}`, undefined, 45_000));
      convs = r.conversations || [];
    } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); return; }
    type Item = vscode.QuickPickItem & { id: string; title: string };
    const items: Item[] = convs.map(c => ({
      label: `${c.kind === 'project' ? '$(folder)' : '$(comment)'} ${c.title || (c.kind === 'project' ? 'Untitled Project' : 'Main chat')}`,
      description: (c.id === (acc.conversation || '') || (!acc.conversation && c.kind !== 'project')) ? 'current' : c.kind === 'project' ? 'Project' : '',
      id: c.kind === 'project' ? c.id : (c.id || ''), title: c.title || (c.kind === 'project' ? 'Untitled Project' : 'Main chat'),
    }));
    if (!items.length) { items.push({ label: '$(comment) Main chat', id: '', title: 'Main chat' }); }
    const pick = await vscode.window.showQuickPick(items, {
      title: `Hark: where should your messages go? (${acc.email || acc.label || 'account'})`, ignoreFocusOut: true,
      placeHolder: 'Pick the Hark chat or Project that receives what you write here', matchOnDescription: true,
    });
    if (!pick) { return; }
    try {
      await this.bridge.call('/bridge/hark/link', { account: acc.id, conversation: pick.id, title: pick.title, enabled: true, test }, 45_000);
      await this.load();
      vscode.window.showInformationMessage(`Hark: your messages now go to “${pick.title}”${acc.email ? ` (${acc.email})` : ''}.`);
    } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
  }

  async toggle(): Promise<void> {
    await this.load();
    const l = this.snap.link;
    if (!l?.linked) { return this.link(); }
    try {
      await this.bridge.call('/bridge/hark/link', { enabled: !l.enabled });
      await this.load();
      vscode.window.showInformationMessage(`Hark: sending your messages to Hark is ${l.enabled ? 'off' : 'on'}.`);
    } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
  }

  async editText(): Promise<void> {
    await this.load();
    const v = await vscode.window.showInputBox({
      title: 'Hark: message sent to Hark', ignoreFocusOut: true,
      prompt: '[MESSAGE] is replaced by what you wrote in VS Code',
      value: this.snap.link?.text || 'A message from HarkMCP has been sent by the user: [MESSAGE]',
    });
    if (v === undefined) { return; }
    try { await this.bridge.call('/bridge/hark/link', { text: v }); await this.load(); }
    catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
  }

  /** The accounts hub: every account with its email and usage, plus actions. */
  async manage(): Promise<void> {
    if (!(await this.ready())) { return; }
    await vscode.window.withProgress({ location: vscode.ProgressLocation.Window, title: 'Hark: reading accounts…' }, () => this.load(true));
    type Item = vscode.QuickPickItem & { act: string; id?: string };
    const s = this.snap;
    const items: Item[] = [];
    if (s.accounts.length) { items.push({ label: 'Accounts', kind: vscode.QuickPickItemKind.Separator, act: '' }); }
    for (const a of s.accounts) {
      const usage = [a.plan, a.daily && `today ${meterText(a.daily)}`, a.monthly && `month ${meterText(a.monthly)}`].filter(Boolean).join(' · ');
      items.push({
        label: `${a.active ? '$(pass-filled)' : '$(circle-large-outline)'} ${a.email || a.label || a.id}`,
        description: a.error ? `$(warning) ${a.error}` : usage,
        detail: `→ ${a.conversation_title || 'Main chat'}${a.daily ? ' · ' + resetText(a.daily) : ''}`,
        act: 'account', id: a.id,
      });
    }
    items.push({ label: 'Actions', kind: vscode.QuickPickItemKind.Separator, act: '' });
    items.push({ label: '$(add) Add account…', description: 'paste a session cookie', act: 'add' });
    if (s.accounts.length) {
      items.push({ label: '$(comment-discussion) Change chat…', description: s.link?.conversation_title ? `now: ${s.link.conversation_title}` : '', act: 'chat' });
      items.push({ label: s.link?.enabled ? '$(bell-slash) Stop sending my messages to Hark' : '$(bell) Send my messages to Hark', act: 'toggle' });
      items.push({ label: '$(edit) Edit the message text…', description: s.link?.text ? s.link.text.slice(0, 60) : '', act: 'text' });
      items.push({ label: '$(refresh) Refresh usage', act: 'refresh' });
    }
    const pick = await vscode.window.showQuickPick(items, { title: 'Hark accounts', placeHolder: 'Pick an account to switch or remove it' });
    if (!pick) { return; }
    switch (pick.act) {
      case 'add': { const a = await this.add(); if (a && !this.snap.accounts.some(x => x.active && x.id !== a.id) ) { await this.pickChat(a.id, true); } break; }
      case 'chat': await this.pickChat(); break;
      case 'toggle': await this.toggle(); break;
      case 'text': await this.editText(); break;
      case 'refresh': await this.load(true); await this.manage(); break;
      case 'account': await this.accountActions(pick.id!); break;
    }
  }

  private async accountActions(id: string): Promise<void> {
    const a = this.snap.accounts.find(x => x.id === id);
    if (!a) { return; }
    type Item = vscode.QuickPickItem & { act: string };
    const items: Item[] = [];
    if (!a.active) { items.push({ label: '$(arrow-swap) Use this account', description: 'your messages go to its chat', act: 'use' }); }
    items.push({ label: '$(comment-discussion) Change its chat…', description: a.conversation_title || 'Main chat', act: 'chat' });
    items.push({ label: '$(key) Update its session…', description: 'after signing in again', act: 'resign' });
    items.push({ label: '$(trash) Remove this account', act: 'remove' });
    const pick = await vscode.window.showQuickPick(items, { title: a.email || a.label || a.id });
    if (!pick) { return; }
    try {
      if (pick.act === 'use') {
        await this.bridge.call('/bridge/hark/link', { account: id });
        await this.load();
        vscode.window.showInformationMessage(`Hark: using ${a.email || 'that account'} → ${a.conversation_title || 'Main chat'}.`);
      } else if (pick.act === 'chat') {
        await this.bridge.call('/bridge/hark/link', { account: id });
        await this.pickChat(id);
      } else if (pick.act === 'resign') {
        await this.add();
      } else if (pick.act === 'remove') {
        const ok = await vscode.window.showWarningMessage(`Remove ${a.email || 'this account'} from harkmcp?`, { modal: true }, 'Remove');
        if (ok === 'Remove') { await this.bridge.call('/bridge/hark/accounts/remove', { id }); await this.load(); }
      }
    } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
  }

  /** The usage guard's "Switch account" button: the user picks an account, then Hark there is asked to catch up. */
  async switchAndHandoff(): Promise<void> {
    await this.load(true);
    type Item = vscode.QuickPickItem & { id?: string; add?: boolean };
    const items: Item[] = this.snap.accounts.filter(a => !a.active).map(a => ({
      label: `$(account) ${a.email || a.label || a.id}`,
      description: [a.plan, a.daily && `today ${meterText(a.daily)}`].filter(Boolean).join(' · '),
      detail: `→ ${a.conversation_title || 'Main chat'}`, id: a.id,
    }));
    items.push({ label: '$(add) Add another account…', add: true });
    const pick = await vscode.window.showQuickPick(items, { title: 'Continue in another Hark account',
      placeHolder: 'Hark there will read AGENTS.md and HANDOFF.md and catch up on the project' });
    if (!pick) { return; }
    let id = pick.id;
    if (pick.add) { const a = await this.add(); if (!a) { return; } id = a.id; }
    try {
      await this.bridge.call('/bridge/hark/link', { account: id, enabled: true });
      await this.bridge.call('/bridge/hark/handoff', {}, 60_000);
      await this.load();
      const a = this.snap.accounts.find(x => x.id === id);
      vscode.window.showInformationMessage(`Hark: switched to ${a?.email || 'the new account'} and asked it to catch up on the project.`);
    } catch (e: any) { vscode.window.showErrorMessage(`Hark: ${e.message}`); }
  }
}
