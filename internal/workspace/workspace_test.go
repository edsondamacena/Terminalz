package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"openterminal/internal/vault"
)

const (
	idA = "11111111-1111-4111-8111-111111111111"
	idB = "22222222-2222-4222-8222-222222222222"
)

func TestSaveAndReopen(t *testing.T) {
	dir, key := t.TempDir(), vault.RandomKey()
	s := New(dir)
	if err := s.SaveLayout(Layout{}); err == nil {
		t.Fatal("gravou sem chave")
	}
	s.SetKey(key)
	layout := Layout{ActiveID: idB, Tabs: []Tab{{ID: idA, Kind: "local", Shell: "bash", Cwd: "/tmp"}, {ID: idB, Kind: "ssh"}}}
	if err := s.SaveLayout(layout); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{idA, idB} {
		if err := s.SaveHistory(id, History{Cols: 80, Rows: 24, Data: "senha-secreta " + id}); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, Dir, "*"))
	if len(files) != 3 {
		t.Fatalf("arquivos %v", files)
	}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		if bytes.Contains(data, []byte("senha-secreta")) {
			t.Fatalf("%s em claro", f)
		}
	}

	again := New(dir)
	again.SetKey(key)
	got, err := again.Layout()
	if err != nil || got.ActiveID != idB || len(got.Tabs) != 2 || got.Tabs[0].Cwd != "/tmp" {
		t.Fatalf("lista %+v, %v", got, err)
	}
	h, err := again.History(idA)
	if err != nil || h.Data != "senha-secreta "+idA {
		t.Fatalf("texto %+v, %v", h, err)
	}

	// Aba fechada: o texto dela some do disco.
	if err := again.SaveLayout(Layout{Tabs: layout.Tabs[:1]}); err != nil {
		t.Fatal(err)
	}
	if h, err := again.History(idB); err != nil || h.Data != "" {
		t.Fatalf("texto da aba fechada %+v, %v", h, err)
	}

	other := New(dir)
	other.SetKey(vault.RandomKey())
	if _, err := other.Layout(); err == nil {
		t.Fatal("abriu com outra chave")
	}
	if err := again.SaveHistory("../fora", History{}); err == nil {
		t.Fatal("aceitou id fora do formato")
	}
}
