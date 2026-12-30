//go:build !windows

package bridge

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"openterminal/internal/cloudsync"
	"openterminal/internal/session"
	"openterminal/internal/vault"
	"openterminal/internal/workspace"
)

const testPassword = "senha-mestra-1"

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("esperando %s", what)
}

func exists(path string) func() bool {
	return func() bool {
		_, err := os.Stat(path)
		return err == nil
	}
}

// Fecha o app com um shell aberto e abre de novo: a aba volta com o texto, desconectada, e
// reconectar abre o shell na mesma pasta.
func TestWorkspaceSurvivesRestart(t *testing.T) {
	dataDir, workDir := t.TempDir(), t.TempDir()
	workDir, _ = filepath.EvalSymlinks(workDir)

	first, err := newServices(dataDir, vault.TestKDF)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.vaultService.Create(testPassword, testPassword); err != nil {
		t.Fatal(err)
	}
	ws := first.workspaceService
	opened, err := first.sessionService.OpenLocal("sh")
	if err != nil {
		t.Skip("sem sh:", err)
	}
	id := opened.SessionID
	layout := workspace.Layout{ActiveID: id, Tabs: []workspace.Tab{{ID: id, Kind: "local", Title: "Meu shell", Shell: "sh"}}}
	if err := ws.SaveLayout(layout); err != nil || len(ws.layout.Tabs) != 0 {
		t.Fatalf("gravou antes do Load: %+v, %v", ws.layout, err)
	}
	if got, err := ws.Load(); err != nil || len(got.Tabs) != 0 {
		t.Fatalf("primeiro Load = %+v, %v", got, err)
	}
	if err := first.sessionService.Resize(id, 80, 24); err != nil {
		t.Fatal(err)
	}
	_ = first.sessionService.Write(id, "cd '"+workDir+"' && touch entrou\n")
	waitFor(t, "o cd", exists(filepath.Join(workDir, "entrou")))
	if err := ws.SaveLayout(layout); err != nil {
		t.Fatal(err)
	}
	// Texto continua sendo salvo com o cofre bloqueado.
	first.store.Lock()
	if err := ws.SaveHistory(id, workspace.History{Cols: 80, Rows: 24, Data: "conversa com a IA"}); err != nil {
		t.Fatal(err)
	}
	if err := ws.SaveHistory("99999999-9999-4999-8999-999999999999", workspace.History{Cols: 80, Rows: 24, Data: "x"}); err != nil {
		t.Fatal(err)
	}
	if files, _ := os.ReadDir(filepath.Join(dataDir, workspace.Dir)); len(files) != 2 {
		t.Fatalf("aba já fechada foi gravada: %v", files)
	}
	first.Shutdown(context.Background())

	second, err := newServices(dataDir, vault.TestKDF)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Shutdown(context.Background())
	if _, err := second.workspaceService.Load(); err == nil {
		t.Fatal("abriu as abas com o cofre bloqueado")
	}
	if err := second.vaultService.Unlock(testPassword); err != nil {
		t.Fatal(err)
	}
	got, err := second.workspaceService.Load()
	if err != nil || len(got.Tabs) != 1 || got.ActiveID != id {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	tab := got.Tabs[0]
	if tab.Title != "Meu shell" || tab.State != session.StateDisconnected || tab.History.Data != "conversa com a IA" || tab.Cwd != workDir {
		t.Fatalf("aba restaurada %+v", tab)
	}
	if n := second.sessions.ActiveCount(); n != 0 {
		t.Fatalf("restaurar abriu %d sessões", n)
	}
	if err := second.sessionService.Reconnect(id); err != nil {
		t.Fatal(err)
	}
	if err := second.sessionService.Resize(id, 80, 24); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a reconexão", func() bool { return second.sessions.ActiveCount() == 1 })
	_ = second.sessionService.Write(id, "touch voltou\n")
	waitFor(t, "o shell na mesma pasta", exists(filepath.Join(workDir, "voltou")))

	// Desligar a opção apaga o que estava salvo.
	if _, err := second.appService.UpdatePreferences(PreferencesPatch{"restoreTabs": false}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, workspace.Dir)); !os.IsNotExist(err) {
		t.Fatalf("as abas continuam no disco: %v", err)
	}
}

func TestLastLinesCutsAtLineBreak(t *testing.T) {
	if got := lastLines("aaa\r\nbbb\r\nccc", 6); got != "ccc" {
		t.Fatalf("%q", got)
	}
	if got := lastLines("curto", 10); got != "curto" {
		t.Fatalf("%q", got)
	}
}

func TestOpenRemoteMakesDisconnectedCopy(t *testing.T) {
	s, err := newServices(t.TempDir(), vault.TestKDF)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	id := "11111111-1111-4111-8111-111111111111"
	s.workspaceService.remote = []cloudsync.DeviceTabs{{Device: "aa", Tabs: []cloudsync.SharedTab{{
		Tab:     workspace.Tab{ID: id, Kind: "local", Title: "notebook", Shell: "sh"},
		History: workspace.History{Cols: 80, Rows: 24, Data: "log"},
	}}}}
	got, err := s.workspaceService.OpenRemote("aa", id)
	if err != nil || got.ID == id || got.History.Data != "log" || got.State != session.StateDisconnected {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := s.sessions.Get(got.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.workspaceService.OpenRemote("bb", id); err == nil {
		t.Fatal("abriu aba de aparelho desconhecido")
	}
	// Bloquear o cofre descarta o que veio da nuvem.
	if err := s.vaultService.Create(testPassword, testPassword); err != nil {
		t.Fatal(err)
	}
	s.store.Lock()
	if _, err := s.workspaceService.OpenRemote("aa", id); err == nil {
		t.Fatal("texto da nuvem continuou na memória com o cofre bloqueado")
	}
}
