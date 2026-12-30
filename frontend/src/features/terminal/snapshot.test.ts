import { SerializeAddon } from '@xterm/addon-serialize';
import { Terminal } from '@xterm/xterm';
import { describe, expect, it } from 'vitest';
import { createReconnectGuard, takeSnapshot, writeHistory } from './snapshot';

// O xterm sem open() só usa o parser e o buffer: roda no Node.
function terminal(cols = 40, rows = 6) {
  const term = new Terminal({ allowProposedApi: true, cols, rows, scrollback: 1000 });
  const serializer = new SerializeAddon();
  term.loadAddon(serializer);
  return { term, serializer };
}

const settle = (term: Terminal) =>
  new Promise<void>((resolve) => {
    // Os callbacks aninhados do guarda enfileiram novas escritas: algumas voltas bastam.
    let turns = 5;
    const next = () => {
      if (turns-- === 0) resolve();
      else term.write('', next);
    };
    next();
  });

const write = (term: Terminal, data: string) =>
  new Promise<void>((resolve) => {
    term.write(data, resolve);
  });

function text(term: Terminal): string {
  const buffer = term.buffer.active;
  const lines: string[] = [];
  for (let i = 0; i < buffer.length; i++)
    lines.push(buffer.getLine(i)?.translateToString(true) ?? '');
  return lines.join('\n').trimEnd();
}

describe('texto salvo da aba', () => {
  it('volta igual, com cores e histórico, e marca o fim', async () => {
    const a = terminal();
    for (let i = 1; i <= 30; i++) await write(a.term, `linha ${String(i)}\r\n`);
    await write(a.term, '\x1b[31mvermelho\x1b[0m $ ');
    const snap = takeSnapshot(a.term, a.serializer);

    const b = terminal(100, 30);
    await new Promise<void>((resolve) => {
      writeHistory(b.term, { ...snap, savedAt: '2026-12-30T12:00:00Z' }, resolve);
    });
    const out = text(b.term);
    expect(out.startsWith(text(a.term))).toBe(true);
    expect(out).toContain('Histórico salvo até');
    expect(b.serializer.serialize()).toContain('\x1b[31mvermelho');
  });

  it('não repete a marca ao restaurar de novo sem saída nova', async () => {
    let snap = { cols: 80, rows: 6, data: 'OLT# ' };
    for (let i = 0; i < 3; i++) {
      const { term, serializer } = terminal();
      await new Promise<void>((resolve) => {
        writeHistory(term, { ...snap, savedAt: '2026-12-30T12:00:00Z' }, resolve);
      });
      snap = takeSnapshot(term, serializer);
      expect(text(term).match(/Histórico salvo/g)).toHaveLength(1);
    }
  });

  it('guarda como texto o que estava em tela cheia', async () => {
    const { term, serializer } = terminal();
    await write(term, '$ ia\r\n\x1b[?1049h\x1b[Hresposta da IA\r\nsegunda linha');
    const { data } = takeSnapshot(term, serializer);
    expect(data).not.toContain('\x1b[?1049h');
    const b = terminal();
    await write(b.term, data);
    expect(b.term.buffer.active.type).toBe('normal');
    expect(text(b.term)).toMatch(/\$ ia[\s\S]*resposta da IA\nsegunda linha/);
  });
});

describe('reconectar na mesma aba', () => {
  it('sessão que limpa a tela não apaga o texto anterior', async () => {
    const { term, serializer } = terminal();
    const guard = createReconnectGuard(term, serializer);
    await write(term, 'log antigo 1\r\nlog antigo 2');
    guard.down();
    await settle(term);
    await write(term, guard.filter('\x1b[3J\x1b[2J\x1b[Hbem-vindo\r\n> '));
    expect(text(term)).toMatch(/log antigo 1\nlog antigo 2[\s\S]*bem-vindo\n>/);
  });

  it('sai da tela cheia sem perder o que estava nela', async () => {
    const { term, serializer } = terminal();
    const guard = createReconnectGuard(term, serializer);
    await write(term, '$ ia\r\n\x1b[?1049h\x1b[?1000h\x1b[Hresposta da IA');
    guard.down();
    await settle(term);
    expect(term.buffer.active.type).toBe('normal');
    expect(term.modes.mouseTrackingMode).toBe('none');
    await write(term, guard.filter('novo prompt'));
    expect(text(term)).toMatch(/\$ ia\nresposta da IA\nnovo prompt/);
  });

  it('não mexe na saída de quem nunca caiu', () => {
    const { term, serializer } = terminal();
    expect(createReconnectGuard(term, serializer).filter('\x1b[2J')).toBe('\x1b[2J');
  });
});
