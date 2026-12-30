// Texto do terminal para salvar e devolver a aba, e a proteção dele quando a sessão reconecta.
import type { SerializeAddon } from '@xterm/addon-serialize';
import type { Terminal } from '@xterm/xterm';
import type { TabHistory } from '@shared/model/types';
import { t } from '../../i18n/pt-BR';

/** Linhas acima da tela que ficam salvas por aba. */
export const SAVED_LINES = 5_000;

const ALT_ON = '\x1b[?1049h\x1b[H';
/** Sai da tela cheia e desliga o que o programa tinha ligado (mouse, colagem, teclas, rolagem). */
const RESET_MODES =
  '\x1b[?1049l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1004l\x1b[?1006l\x1b[?2004l\x1b[?1l\x1b[?6l' +
  '\x1b[?7h\x1b[?25h\x1b>\x1b[4l\x1b[r\x1b[0m';

/** Separa a tela normal da tela cheia (vim, htop, IA em tela cheia), que vira texto comum. */
export function splitAlt(serialized: string): { normal: string; alt: string } {
  const at = serialized.lastIndexOf(ALT_ON);
  if (at < 0) return { normal: serialized, alt: '' };
  return { normal: serialized.slice(0, at), alt: serialized.slice(at + ALT_ON.length) };
}

/** Última linha escrita da tela (a contar de 0) e o texto dela; -1 com a tela vazia. */
function lastLine(term: Terminal): { row: number; text: string } {
  const buffer = term.buffer.active;
  for (let row = term.rows - 1; row >= 0; row--) {
    const text = buffer.getLine(buffer.baseY + row)?.translateToString(true);
    if (text) return { row, text };
  }
  return { row: -1, text: '' };
}

/** Leva o cursor para depois da última linha escrita: um programa pode tê-lo deixado no meio. */
function park(term: Terminal): string {
  const { row } = lastLine(term);
  return row < 0 ? '\x1b[0m\x1b[H' : `\x1b[0m\x1b[${String(row + 1)};1H\r\n`;
}

export function takeSnapshot(
  term: Terminal,
  serializer: SerializeAddon,
): { cols: number; rows: number; data: string } {
  const { normal, alt } = splitAlt(
    serializer.serialize({ scrollback: SAVED_LINES, excludeModes: true }),
  );
  return {
    cols: term.cols,
    rows: term.rows,
    data: alt ? `${normal}\x1b[0m\r\n${alt}` : normal,
  };
}

function when(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime())
    ? iso
    : d.toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'short' });
}

/** Escreve o texto salvo no tamanho original e marca onde ele termina. */
export function writeHistory(term: Terminal, history: TabHistory, done: () => void): void {
  term.resize(history.cols, history.rows);
  term.write(history.data, () => {
    // Restaurada de novo sem saída nova: a marca anterior continua valendo.
    const marked = lastLine(term).text.startsWith(`── ${t.terminal.restoredMark('')}`);
    const mark = `\x1b[2m── ${t.terminal.restoredMark(when(history.savedAt))} ──\x1b[0m\r\n`;
    term.write(park(term) + (marked ? '' : mark), done);
  });
}

// eslint-disable-next-line no-control-regex -- ESC é o que precisa ser reconhecido
const REPAINT = /\x1b\[(?:0?;?0?|1;1)?H|\x1b\[[23]J|\x1bc/;
// eslint-disable-next-line no-control-regex -- ESC é o que precisa ser reconhecido
const WIPE = /\x1b\[3J|\x1bc/g;
/** Por quanto tempo, depois da primeira saída, um "limpar tela" ainda é da abertura da sessão. */
const GUARD_MS = 3_000;

/**
 * Sessão nova na mesma aba: muitos equipamentos, e todo shell do Windows, limpam a tela ao entrar,
 * o que apagaria o fim do texto anterior. O guarda empurra esse texto para o histórico antes.
 */
export function createReconnectGuard(
  term: Terminal,
  serializer: SerializeAddon,
): { arm: () => void; down: () => void; filter: (data: string) => string } {
  let armed = false;
  let firstAt = 0;
  return {
    /** Só protege: o texto restaurado já está arrumado. */
    arm() {
      armed = true;
      firstAt = 0;
    },
    down() {
      if (armed && firstAt === 0) return;
      armed = true;
      firstAt = 0;
      // No callback: a saída que ainda está na fila do xterm entra antes.
      term.write('', () => {
        const { alt } =
          term.buffer.active.type === 'alternate'
            ? splitAlt(serializer.serialize({ scrollback: 0, excludeModes: true }))
            : { alt: '' };
        if (!alt) {
          term.write(RESET_MODES + (term.buffer.active.cursorX > 0 ? park(term) : ''));
          return;
        }
        term.write(RESET_MODES, () => {
          term.write(`${park(term)}${alt}\x1b[0m`, () => {
            term.write(park(term));
          });
        });
      });
    },
    filter(data) {
      if (!armed) return data;
      if (firstAt === 0) firstAt = Date.now();
      if (Date.now() - firstAt > GUARD_MS) {
        armed = false;
        return data;
      }
      if (!REPAINT.test(data)) return data;
      armed = false;
      // Só as linhas usadas sobem: o texto antigo fica encostado no começo da sessão nova.
      const used = term.buffer.active.cursorY + 1;
      const push = `\x1b[${String(term.rows)};1H${'\r\n'.repeat(used)}\x1b[H`;
      return push + data.replace(WIPE, (m) => (m === '\x1bc' ? '\x1b[H\x1b[2J' : ''));
    },
  };
}
