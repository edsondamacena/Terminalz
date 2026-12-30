// Salva as abas abertas e o texto delas, e as devolve quando o cofre abre. O texto vai de tempos
// em tempos, não só ao fechar: queda de energia ou reinício do PC perde no máximo alguns segundos.
import type { RestoredTab, SavedTab, TabHistory } from '@shared/model/types';
import { useSessions, type NewTab, type Tab } from '../../stores/sessions';
import { useUi } from '../../stores/ui';
import { useVault } from '../../stores/vault';
import { toastError } from '../../ui/Toast';
import { homeOf, rememberPath } from '../sftp/openSftp';
import { terminalOf } from './terminalRegistry';

const LAYOUT_DELAY = 400;
const HISTORY_EVERY = 5_000;

const histories = new Map<string, TabHistory>();
const dirty = new Set<string>();
let ready = false;
let loading = false;

/** Texto salvo com que a aba deve nascer. */
export function historyOf(id: string): TabHistory | undefined {
  return histories.get(id);
}

export function markDirty(id: string): void {
  dirty.add(id);
}

/** Registra o texto e a pasta da aba restaurada e devolve a aba para a barra. */
export function adoptRestored(tab: RestoredTab): NewTab {
  if (tab.kind === 'sftp') rememberPath(tab.id, tab.path || '/');
  else if (tab.history.cols > 0) histories.set(tab.id, tab.history);
  return {
    id: tab.id,
    kind: tab.kind,
    title: tab.title,
    hostId: tab.hostId,
    shell: tab.kind === 'local' ? tab.shell : null,
    state: tab.state,
  };
}

function toSaved(tab: Tab): SavedTab {
  return {
    id: tab.id,
    kind: tab.kind,
    title: tab.title,
    hostId: tab.hostId,
    shell: tab.shell ?? '',
    cwd: '',
    path: tab.kind === 'sftp' ? homeOf(tab.id) : '',
  };
}

function enabled(): boolean {
  return ready && (useUi.getState().settings?.restoreTabs ?? false);
}

async function saveLayout(): Promise<void> {
  if (!enabled()) return;
  const { tabs, activeId } = useSessions.getState();
  await window.openterminal.workspace.saveLayout(tabs.map(toSaved), activeId ?? '');
}

async function saveHistories(): Promise<void> {
  if (!enabled()) return;
  const ids = [...dirty];
  dirty.clear();
  await Promise.all(
    ids.map(async (id) => {
      const tab = useSessions.getState().tabs.find((x) => x.id === id);
      if (!tab || tab.kind === 'sftp') return;
      // Aba ainda montando ou recebendo o texto salvo: gravar agora trocaria o texto por vazio.
      const snapshot = terminalOf(id)?.snapshot();
      const res = snapshot && (await window.openterminal.workspace.saveHistory(id, snapshot));
      if (!res?.ok) dirty.add(id);
    }),
  );
}

/** Salva tudo já (fechar a janela, esconder o app). `all` inclui abas sem saída nova. */
export async function flushWorkspace(all = false): Promise<void> {
  if (all) for (const tab of useSessions.getState().tabs) dirty.add(tab.id);
  await saveLayout();
  await saveHistories();
}

async function load(): Promise<void> {
  if (ready || loading) return;
  loading = true;
  const res = await window.openterminal.workspace.load();
  loading = false;
  if (!res.ok) {
    toastError(res.error);
    return;
  }
  ready = true;
  useSessions.getState().restore(res.value.tabs.map(adoptRestored), res.value.activeId);
  // Abas abertas antes do desbloqueio entram na lista agora.
  void flushWorkspace(true);
}

/** Só o que é salvo: latência e estado mudam o tempo todo e não contam. */
function layoutKey(tabs: Tab[], activeId: string | null): string {
  return JSON.stringify([activeId, tabs.map((tab) => [tab.id, tab.title])]);
}

let installed = false;

export function installPersistence(): void {
  if (installed) return;
  installed = true;
  useVault.subscribe(({ status }) => {
    if (status?.state === 'unlocked') void load();
    // Cofre apagado: o próximo começa com a sua própria lista.
    if (status?.state === 'nonexistent') ready = false;
  });
  let key = '';
  let timer: ReturnType<typeof setTimeout> | undefined;
  useSessions.subscribe(({ tabs, activeId }) => {
    const next = layoutKey(tabs, activeId);
    if (next === key) return;
    key = next;
    for (const id of histories.keys()) if (!tabs.some((tab) => tab.id === id)) histories.delete(id);
    clearTimeout(timer);
    timer = setTimeout(() => void saveLayout(), LAYOUT_DELAY);
  });
  setInterval(() => {
    if (dirty.size > 0) void saveHistories();
  }, HISTORY_EVERY);
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden') void flushWorkspace();
  });
}
