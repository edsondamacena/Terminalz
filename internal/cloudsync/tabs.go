package cloudsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"openterminal/internal/vault"
	"openterminal/internal/workspace"
)

// Abas na nuvem: um arquivo por aparelho, cifrado com a mesma chave do cofre da nuvem. Cada
// aparelho só escreve o seu, então não há conflito para juntar; os outros apenas leem.

const (
	tabsPrefix  = "terminalz-tabs-"
	tabsSuffix  = ".sync"
	tabsFormat  = "terminalz-tabs"
	tabsVersion = 1
)

// ErrNoCloud: conta desligada ou cofre bloqueado; tenta-se de novo quando o sync voltar.
var ErrNoCloud = errors.New("a sincronização está desligada ou bloqueada")

// FileRemote é o Remote que também guarda arquivos avulsos por nome.
type FileRemote interface {
	ListFiles(ctx context.Context, prefix string) ([]string, error)
	DownloadFile(ctx context.Context, name string) ([]byte, error)
	UploadFile(ctx context.Context, name string, data []byte) error
	DeleteFile(ctx context.Context, name string) error
}

// SharedTab é uma aba com o texto dela.
type SharedTab struct {
	workspace.Tab
	History workspace.History `json:"history"`
}

// DeviceTabs são as abas de um aparelho.
type DeviceTabs struct {
	Device    string      `json:"device"`
	Name      string      `json:"name"`
	UpdatedAt string      `json:"updatedAt"`
	Tabs      []SharedTab `json:"tabs"`
}

type tabsEnvelope struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Device  string `json:"device"`
	Data    []byte `json:"data"`
}

func tabsAD(device string) []byte {
	return fmt.Appendf(nil, "%s:v%d|%s", tabsFormat, tabsVersion, device)
}

// cloud devolve a nuvem, uma cópia da chave e o id deste aparelho.
func (e *Engine) cloud() (FileRemote, []byte, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	files, ok := e.remote.(FileRemote)
	if !ok || len(e.key) == 0 || e.st.Device == "" {
		return nil, nil, "", ErrNoCloud
	}
	return files, append([]byte(nil), e.key...), e.st.Device, nil
}

// KeyID muda quando a chave da nuvem muda (troca da senha mestra). Vazio sem nuvem.
func (e *Engine) KeyID() string {
	_, key, _, err := e.cloud()
	if err != nil {
		return ""
	}
	vault.Zero(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	return fmt.Sprintf("%x", e.st.Salt)
}

// PushTabs publica as abas deste aparelho; sem nenhuma, apaga o arquivo.
func (e *Engine) PushTabs(ctx context.Context, name string, tabs []SharedTab) error {
	files, key, device, err := e.cloud()
	if err != nil {
		return err
	}
	defer vault.Zero(key)
	file := tabsPrefix + device + tabsSuffix
	if len(tabs) == 0 {
		return files.DeleteFile(ctx, file)
	}
	packed, err := workspace.Pack(DeviceTabs{Device: device, Name: name,
		UpdatedAt: e.now().UTC().Format(time.RFC3339), Tabs: tabs})
	if err != nil {
		return err
	}
	env := tabsEnvelope{Format: tabsFormat, Version: tabsVersion, Device: device}
	if env.Data, err = vault.Seal(key, packed, tabsAD(device)); err != nil {
		return err
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return files.UploadFile(ctx, file, data)
}

// PullTabs lê as abas dos outros aparelhos. Arquivo que não abre (chave antiga, corrompido) é
// pulado: o dono o regrava na próxima vez que sincronizar.
func (e *Engine) PullTabs(ctx context.Context) ([]DeviceTabs, error) {
	files, key, own, err := e.cloud()
	if err != nil {
		return nil, err
	}
	defer vault.Zero(key)
	names, err := files.ListFiles(ctx, tabsPrefix)
	if err != nil {
		return nil, err
	}
	out := []DeviceTabs{}
	for _, name := range names {
		device := strings.TrimSuffix(strings.TrimPrefix(name, tabsPrefix), tabsSuffix)
		if device == own {
			continue
		}
		data, err := files.DownloadFile(ctx, name)
		if errors.Is(err, ErrNoFile) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if d, ok := openTabs(data, key, device); ok && len(d.Tabs) > 0 {
			out = append(out, d)
		}
	}
	return out, nil
}

func openTabs(data, key []byte, device string) (DeviceTabs, bool) {
	var env tabsEnvelope
	if json.Unmarshal(data, &env) != nil || env.Format != tabsFormat || env.Version != tabsVersion ||
		env.Device != device {
		return DeviceTabs{}, false
	}
	packed, err := vault.Unseal(key, env.Data, tabsAD(device))
	if err != nil {
		return DeviceTabs{}, false
	}
	var d DeviceTabs
	if workspace.Unpack(packed, &d) != nil {
		return DeviceTabs{}, false
	}
	d.Device = device
	return d, true
}
