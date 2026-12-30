import { t } from '../../i18n/pt-BR';
import { useSessions, type Tab } from '../../stores/sessions';
import { useVault } from '../../stores/vault';
import { toastError } from '../../ui/Toast';
import { focusUnlock } from '../vault/UnlockScreen';
import { stopAutoReconnect } from './autoReconnect';
import { focusTerminal } from './terminalRegistry';

/** Aba parada que o botão Reconectar põe no ar. */
export function canReconnect(tab: Tab): boolean {
  return tab.state === 'disconnected' || tab.state === 'error';
}

export async function reconnectAll(): Promise<void> {
  await Promise.all(useSessions.getState().tabs.filter(canReconnect).map(reconnect));
}

/** Reconecta a aba; com o cofre bloqueado, leva ao desbloqueio. */
export async function reconnect(tab: Tab): Promise<void> {
  stopAutoReconnect(tab.id);
  // Shell local não usa credencial do cofre.
  if (tab.kind !== 'local' && useVault.getState().status?.state !== 'unlocked') {
    toastError(t.terminal.unlockToReconnect);
    focusUnlock();
    return;
  }
  useSessions.getState().setState(tab.id, 'connecting', null, null);
  // O botão da faixa some com o clique: o foco vai para o terminal (só se a aba estiver visível).
  focusTerminal(tab.id);
  const res = await window.openterminal.sessions.reconnect(tab.id);
  if (!res.ok) {
    toastError(res.error);
    // Recusada antes de discar (host excluído, por exemplo): a faixa com o botão volta.
    useSessions.getState().setState(tab.id, 'disconnected', res.error.message, null);
  }
}
