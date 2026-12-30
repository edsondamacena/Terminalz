package cloudsync

import (
	"context"
	"errors"
	"strings"
	"testing"

	"openterminal/internal/vault"
	"openterminal/internal/workspace"
)

// filesRemote soma arquivos avulsos à nuvem falsa.
type filesRemote struct {
	memRemote
	files map[string][]byte
}

func (r *filesRemote) ListFiles(_ context.Context, prefix string) ([]string, error) {
	names := []string{}
	for name := range r.files {
		if strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	return names, nil
}

func (r *filesRemote) DownloadFile(_ context.Context, name string) ([]byte, error) {
	if data, ok := r.files[name]; ok {
		return data, nil
	}
	return nil, ErrNoFile
}

func (r *filesRemote) UploadFile(_ context.Context, name string, data []byte) error {
	r.files[name] = data
	return nil
}

func (r *filesRemote) DeleteFile(_ context.Context, name string) error {
	delete(r.files, name)
	return nil
}

func tabsEngine(device string, key []byte, r Remote) *Engine {
	e := NewEngine(newMemStore(), fastKDF, nil)
	e.remote, e.key, e.st.Device = r, key, device
	return e
}

func TestTabsBetweenDevices(t *testing.T) {
	ctx := context.Background()
	cloud, key := &filesRemote{files: map[string][]byte{}}, vault.RandomKey()
	pc, phone := tabsEngine("aa", key, cloud), tabsEngine("bb", key, cloud)
	tab := SharedTab{Tab: workspace.Tab{ID: "x", Title: "OLT"}, History: workspace.History{Data: "gpon 2/7"}}
	if err := pc.PushTabs(ctx, "pc", []SharedTab{tab}); err != nil {
		t.Fatal(err)
	}
	for _, data := range cloud.files {
		if strings.Contains(string(data), "OLT") {
			t.Fatal("abas em claro na nuvem")
		}
	}
	got, err := phone.PullTabs(ctx)
	if err != nil || len(got) != 1 || got[0].Name != "pc" || got[0].Device != "aa" || got[0].Tabs[0].History.Data != "gpon 2/7" {
		t.Fatalf("celular leu %+v, %v", got, err)
	}
	if own, _ := pc.PullTabs(ctx); len(own) != 0 {
		t.Fatalf("o PC viu as próprias abas: %+v", own)
	}
	// Arquivo de um aparelho passado por outro, ou com outra chave, não abre.
	cloud.files[tabsPrefix+"cc"+tabsSuffix] = cloud.files[tabsPrefix+"aa"+tabsSuffix]
	if got, _ := phone.PullTabs(ctx); len(got) != 1 {
		t.Fatalf("aceitou arquivo trocado: %+v", got)
	}
	if got, err := tabsEngine("dd", vault.RandomKey(), cloud).PullTabs(ctx); err != nil || len(got) != 0 {
		t.Fatalf("outra chave: %+v, %v", got, err)
	}
	if err := pc.PushTabs(ctx, "pc", nil); err != nil || cloud.files[tabsPrefix+"aa"+tabsSuffix] != nil {
		t.Fatalf("lista vazia não apagou o arquivo: %v", err)
	}
	if _, err := tabsEngine("ee", nil, cloud).PullTabs(ctx); !errors.Is(err, ErrNoCloud) {
		t.Fatalf("cofre bloqueado: %v", err)
	}
}
