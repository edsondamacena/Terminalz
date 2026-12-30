// Abas abertas em outros aparelhos, lidas do Google Drive; abrir aqui cria uma cópia desconectada.
import { useEffect, useState } from 'react';
import type { RemoteDevice } from '@shared/model/types';
import { t } from '../../i18n/pt-BR';
import { useSessions } from '../../stores/sessions';
import { useUi } from '../../stores/ui';
import { useVault } from '../../stores/vault';
import { Button } from '../../ui/Button';
import { Dialog } from '../../ui/Dialog';
import { DevicesIcon } from '../../ui/icons';
import { toastError } from '../../ui/Toast';
import { adoptRestored, flushWorkspace } from './persist';
import s from './terminal.module.css';

const keyOf = (device: string, tabId: string) => `${device}/${tabId}`;

/** Botão da barra de abas; só aparece com o Google Drive ligado e o cofre aberto. */
export function RemoteTabsButton() {
  const unlocked = useVault((v) => v.status?.state === 'unlocked');
  const enabled = useUi((u) => (u.settings?.restoreTabs && u.settings.syncTabs) ?? false);
  const [connected, setConnected] = useState(false);
  const [open, setOpen] = useState(false);

  useEffect(() => {
    void window.openterminal.sync.getStatus().then((res) => {
      if (res.ok) setConnected(res.value.connected);
    });
    return window.openterminal.sync.onStatus((st) => {
      setConnected(st.connected);
    });
  }, []);

  if (!unlocked || !enabled || !connected) return null;
  return (
    <>
      <Button
        variant="ghost"
        iconOnly
        className="no-drag"
        aria-label={t.terminal.remoteTabs.title}
        title={t.terminal.remoteTabs.title}
        onClick={() => {
          setOpen(true);
        }}
      >
        <DevicesIcon />
      </Button>
      {open && (
        <RemoteTabsDialog
          onClose={() => {
            setOpen(false);
          }}
        />
      )}
    </>
  );
}

function RemoteTabsDialog({ onClose }: { onClose: () => void }) {
  const [devices, setDevices] = useState<RemoteDevice[] | null>(null);
  const [opened, setOpened] = useState<ReadonlySet<string>>(new Set());

  useEffect(() => {
    let alive = true;
    void window.openterminal.workspace.listRemote().then((res) => {
      if (!alive) return;
      if (!res.ok) toastError(res.error);
      setDevices(res.ok ? res.value : []);
    });
    return () => {
      alive = false;
    };
  }, []);

  async function openTabs(device: RemoteDevice, ids: string[]) {
    for (const id of ids) {
      const res = await window.openterminal.workspace.openRemote(device.device, id);
      if (!res.ok) {
        toastError(res.error);
        return;
      }
      useSessions.getState().add(adoptRestored(res.value));
      setOpened((prev) => new Set(prev).add(keyOf(device.device, id)));
    }
    void flushWorkspace(true);
  }

  return (
    <Dialog
      title={t.terminal.remoteTabs.title}
      width={520}
      onClose={onClose}
      actions={<Button onClick={onClose}>{t.common.close}</Button>}
    >
      {devices === null && <p className={s.remoteNote}>{t.terminal.remoteTabs.loading}</p>}
      {devices?.length === 0 && <p className={s.remoteNote}>{t.terminal.remoteTabs.empty}</p>}
      {devices && devices.length > 0 && (
        <>
          <p className={s.remoteNote}>{t.terminal.remoteTabs.hint}</p>
          <div className={s.remoteList}>
            {devices.map((device) => {
              const left = device.tabs.filter((tab) => !opened.has(keyOf(device.device, tab.id)));
              return (
                <section key={device.device}>
                  <div className={s.remoteRow}>
                    <span className={s.remoteName}>
                      <strong>{device.name}</strong>
                      <span className={s.remoteNote}>
                        {t.terminal.remoteTabs.updated(
                          new Date(device.updatedAt).toLocaleString('pt-BR'),
                        )}
                      </span>
                    </span>
                    {left.length > 1 && (
                      <Button
                        onClick={() =>
                          void openTabs(
                            device,
                            left.map((tab) => tab.id),
                          )
                        }
                      >
                        {t.terminal.remoteTabs.openAll}
                      </Button>
                    )}
                  </div>
                  {device.tabs.map((tab) => {
                    const done = opened.has(keyOf(device.device, tab.id));
                    return (
                      <div key={tab.id} className={s.remoteRow}>
                        <span className={s.remoteName}>{tab.title}</span>
                        <Button disabled={done} onClick={() => void openTabs(device, [tab.id])}>
                          {done ? t.terminal.remoteTabs.opened : t.terminal.remoteTabs.openTab}
                        </Button>
                      </div>
                    );
                  })}
                </section>
              );
            })}
          </div>
        </>
      )}
    </Dialog>
  );
}
