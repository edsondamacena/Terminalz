package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"os"
	goruntime "runtime"
	"sync"
	"time"
	"unicode/utf8"

	"openterminal/internal/apperr"
	"openterminal/internal/appwin"
	"openterminal/internal/cloudsync"
	"openterminal/internal/domain"
	"openterminal/internal/localpty"
	"openterminal/internal/session"
	"openterminal/internal/validate"
	"openterminal/internal/vault"
	"openterminal/internal/workspace"
)

const (
	workspaceKeyPref = "workspace.key"
	maxTabs          = 100
	// O texto muda o tempo todo enquanto um terminal está em uso: a nuvem recebe no máximo um
	// envio por minuto, mais o do fechamento.
	tabsUploadDelay = 10 * time.Second
	tabsUploadEvery = time.Minute
	tabsUploadRetry = 3 * time.Minute
	tabsQuitWait    = 4 * time.Second
	// Por aba na nuvem; o texto completo fica no aparelho.
	maxCloudHistory = 512 << 10
)

// RestoredTab é uma aba salva já recriada (desconectada) no gerenciador de sessões.
type RestoredTab struct {
	workspace.Tab
	State   session.State     `json:"state"`
	History workspace.History `json:"history"`
}

type RestoredWorkspace struct {
	Tabs     []RestoredTab `json:"tabs"`
	ActiveID string        `json:"activeId"`
}

// RemoteDevice lista as abas de outro aparelho, sem o texto.
type RemoteDevice struct {
	Device    string          `json:"device"`
	Name      string          `json:"name"`
	UpdatedAt string          `json:"updatedAt"`
	Tabs      []workspace.Tab `json:"tabs"`
}

// WorkspaceService guarda as abas abertas entre execuções e entre aparelhos.
type WorkspaceService struct {
	store       *vault.Store
	files       *workspace.Store
	sessions    *session.Manager
	terminal    *SessionService
	engine      *cloudsync.Engine
	preferences func() (appwin.Preferences, error)

	mu sync.Mutex
	// loaded impede que uma lista vazia, de antes do desbloqueio, apague o que está salvo.
	loaded bool
	layout workspace.Layout
	remote []cloudsync.DeviceTabs

	upMu       sync.Mutex
	dirty      bool
	timer      *time.Timer
	lastUpload time.Time
	lastSum    [sha256.Size]byte
	stopped    bool
	push       sync.Mutex // um envio por vez
}

func newWorkspaceService(store *vault.Store, dataDir string, sessions *session.Manager, terminal *SessionService,
	engine *cloudsync.Engine, preferences func() (appwin.Preferences, error)) *WorkspaceService {
	s := &WorkspaceService{store: store, files: workspace.New(dataDir), sessions: sessions, terminal: terminal,
		engine: engine, preferences: preferences, dirty: true}
	store.OnStatus(func(st vault.Status) {
		if st.State != vault.StateUnlocked {
			s.mu.Lock()
			s.remote = nil
			s.mu.Unlock()
		}
	})
	return s
}

func (s *WorkspaceService) enabled() (restore, sync bool) {
	p, err := s.preferences()
	return err == nil && p.RestoreTabs, err == nil && p.RestoreTabs && p.SyncTabs
}

// openKey abre a chave das abas ou cria uma; precisa do cofre desbloqueado.
func (s *WorkspaceService) openKey() error {
	if s.files.Ready() {
		return nil
	}
	var sealed []byte
	if ok, err := s.store.Preference(workspaceKeyPref, &sealed); err != nil {
		return err
	} else if ok {
		key, err := s.store.OpenSecret(workspaceKeyPref, sealed)
		if err == nil {
			s.files.SetKey(key)
			vault.Zero(key)
			return nil
		}
		if s.store.Status().State != vault.StateUnlocked {
			return apperr.New(apperr.VaultLocked)
		}
		// Chave de um cofre apagado: o que ela cifrou não abre mais.
		_ = s.files.Clear()
	}
	key := vault.RandomKey()
	defer vault.Zero(key)
	sealed, err := s.store.SealSecret(workspaceKeyPref, key)
	if err != nil {
		return err
	}
	if err := s.store.SetPreference(workspaceKeyPref, sealed); err != nil {
		return err
	}
	s.files.SetKey(key)
	return nil
}

// Load recria as abas salvas. A interface chama uma vez, quando o cofre abre; chamada de novo
// (página recarregada), devolve as sessões que já existem.
func (s *WorkspaceService) Load() (RestoredWorkspace, error) {
	out := RestoredWorkspace{Tabs: []RestoredTab{}}
	if s.store.Status().State != vault.StateUnlocked {
		return out, apperr.New(apperr.VaultLocked)
	}
	if err := s.openKey(); err != nil {
		return out, clean(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if on, _ := s.enabled(); !on {
		s.loaded = true
		_ = s.files.Clear()
		return out, nil
	}
	layout, err := s.files.Layout()
	if err != nil {
		// Lista ilegível: começa vazio em vez de travar a abertura.
		log.Printf("abas: %v", err)
		layout = workspace.Layout{}
	}
	s.loaded, s.layout = true, layout
	for _, tab := range layout.Tabs {
		history, err := s.files.History(tab.ID)
		if err != nil {
			log.Printf("abas: texto: %v", err)
		}
		out.Tabs = append(out.Tabs, s.restore(tab, history))
	}
	out.ActiveID = layout.ActiveID
	return out, nil
}

func (s *WorkspaceService) restore(tab workspace.Tab, history workspace.History) RestoredTab {
	if existing, err := s.sessions.Get(tab.ID); err == nil {
		return RestoredTab{Tab: tab, State: existing.State(), History: history}
	}
	// O host pode ter trocado de protocolo desde que a aba foi salva.
	if tab.HostID != nil && tab.Kind != string(session.KindSFTP) {
		if telnet, err := s.terminal.isTelnet(*tab.HostID); err == nil {
			tab.Kind = string(session.KindSSH)
			if telnet {
				tab.Kind = string(session.KindTelnet)
			}
		}
	}
	s.terminal.restore(tab.ID, session.Kind(tab.Kind), tab.HostID, localSpec{shell: tab.Shell, dir: tab.Cwd})
	return RestoredTab{Tab: tab, State: session.StateDisconnected, History: history}
}

func validTab(t workspace.Tab) bool {
	if validate.UUID(t.ID) != nil || !utf8.ValidString(t.Title) || utf8.RuneCountInString(t.Title) > 200 ||
		len(t.Path) > maxRemotePathBytes {
		return false
	}
	switch session.Kind(t.Kind) {
	case session.KindLocal:
		return t.HostID == nil && localpty.ValidShellID(t.Shell)
	case session.KindSSH, session.KindTelnet, session.KindSFTP:
		return t.HostID != nil && validate.UUID(*t.HostID) == nil
	}
	return false
}

// SaveLayout grava a lista de abas, na ordem da barra. A pasta dos shells é preenchida aqui.
func (s *WorkspaceService) SaveLayout(layout workspace.Layout) error {
	if len(layout.Tabs) > maxTabs {
		layout.Tabs = layout.Tabs[:maxTabs]
	}
	for _, tab := range layout.Tabs {
		if !validTab(tab) {
			return apperr.New(apperr.InvalidInput)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if on, _ := s.enabled(); !on || !s.loaded {
		return nil
	}
	known := map[string]string{}
	for _, tab := range s.layout.Tabs {
		known[tab.ID] = tab.Cwd
	}
	for i := range layout.Tabs {
		layout.Tabs[i].Cwd = known[layout.Tabs[i].ID]
	}
	s.layout = layout
	s.refreshCwd()
	if err := s.files.SaveLayout(s.layout); err != nil {
		return clean(err)
	}
	s.touch()
	return nil
}

// refreshCwd atualiza a pasta dos shells no ar; diz se algo mudou. Chamar com mu.
func (s *WorkspaceService) refreshCwd() bool {
	changed := false
	for i, tab := range s.layout.Tabs {
		if tab.Kind != string(session.KindLocal) {
			continue
		}
		if dir := s.sessions.Cwd(tab.ID); dir != "" && dir != tab.Cwd {
			s.layout.Tabs[i].Cwd, changed = dir, true
		}
	}
	return changed
}

// SaveHistory grava o texto de uma aba. Aba fora da lista é ignorada: acabou de ser fechada.
func (s *WorkspaceService) SaveHistory(tabID string, history workspace.History) error {
	if validate.UUID(tabID) != nil || !utf8.ValidString(history.Data) || len(history.Data) > workspace.MaxHistory ||
		history.Cols < 1 || history.Cols > 1000 || history.Rows < 1 || history.Rows > 1000 {
		return apperr.New(apperr.InvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if on, _ := s.enabled(); !on || !s.loaded {
		return nil
	}
	open := false
	for _, tab := range s.layout.Tabs {
		open = open || tab.ID == tabID
	}
	if !open {
		return nil
	}
	history.SavedAt = domain.Now()
	if err := s.files.SaveHistory(tabID, history); err != nil {
		return clean(err)
	}
	if s.refreshCwd() {
		_ = s.files.SaveLayout(s.layout)
	}
	s.touch()
	return nil
}

// ListRemote busca na nuvem as abas dos outros aparelhos.
func (s *WorkspaceService) ListRemote() ([]RemoteDevice, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	devices, err := s.engine.PullTabs(ctx)
	if err != nil {
		if !errors.Is(err, cloudsync.ErrNoCloud) {
			log.Printf("abas: %v", err)
		}
		return nil, clean(&apperr.Error{Code: apperr.InvalidInput,
			Message: "Não foi possível buscar as abas dos outros aparelhos. Confira a sincronização com o Google Drive."})
	}
	s.mu.Lock()
	s.remote = devices
	s.mu.Unlock()
	out := []RemoteDevice{}
	for _, d := range devices {
		item := RemoteDevice{Device: d.Device, Name: d.Name, UpdatedAt: d.UpdatedAt, Tabs: []workspace.Tab{}}
		for _, tab := range d.Tabs {
			if validTab(tab.Tab) {
				item.Tabs = append(item.Tabs, tab.Tab)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// OpenRemote abre aqui uma cópia da aba listada: mesmo host e texto, sessão nova e desconectada.
func (s *WorkspaceService) OpenRemote(device, tabID string) (RestoredTab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.remote {
		if d.Device != device {
			continue
		}
		for _, tab := range d.Tabs {
			if tab.ID != tabID || !validTab(tab.Tab) {
				continue
			}
			copied := tab.Tab
			copied.ID = domain.NewID()
			return s.restore(copied, tab.History), nil
		}
	}
	return RestoredTab{}, apperr.New(apperr.NotFound)
}

// touch marca que há abas novas para a nuvem e agenda o envio.
func (s *WorkspaceService) touch() {
	s.upMu.Lock()
	s.dirty = true
	s.upMu.Unlock()
	s.schedule(tabsUploadDelay)
}

// kick roda quando o sync do cofre termina: a nuvem está acessível.
func (s *WorkspaceService) kick() { s.schedule(time.Second) }

func (s *WorkspaceService) schedule(delay time.Duration) {
	s.upMu.Lock()
	defer s.upMu.Unlock()
	if !s.dirty || s.stopped || s.timer != nil {
		return
	}
	if wait := tabsUploadEvery - time.Since(s.lastUpload); wait > delay {
		delay = wait
	}
	s.timer = time.AfterFunc(delay, func() {
		s.upMu.Lock()
		s.timer = nil
		s.upMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := s.upload(ctx); err != nil && !errors.Is(err, cloudsync.ErrNoCloud) {
			log.Printf("abas: envio: %v", err)
			s.schedule(tabsUploadRetry)
		}
	})
}

// upload manda as abas se algo mudou desde o último envio.
func (s *WorkspaceService) upload(ctx context.Context) error {
	s.push.Lock()
	defer s.push.Unlock()
	keyID := s.engine.KeyID()
	if keyID == "" {
		return cloudsync.ErrNoCloud
	}
	s.mu.Lock()
	restoreOn, syncOn := s.enabled()
	if restoreOn && !s.loaded {
		s.mu.Unlock()
		return nil // antes do Load a lista vazia apagaria as abas deste aparelho na nuvem
	}
	tabs := []cloudsync.SharedTab{}
	if syncOn {
		for _, tab := range s.layout.Tabs {
			history, err := s.files.History(tab.ID)
			if err != nil {
				history = workspace.History{}
			}
			history.Data = lastLines(history.Data, maxCloudHistory)
			tabs = append(tabs, cloudsync.SharedTab{Tab: tab, History: history})
		}
	}
	s.mu.Unlock()

	s.upMu.Lock()
	s.dirty = false // o que mudar durante o envio marca de novo
	s.upMu.Unlock()
	plain, err := json.Marshal(tabs)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(append(plain, keyID...))
	if sum == s.lastSum {
		return nil
	}
	err = s.engine.PushTabs(ctx, deviceName(), tabs)
	s.upMu.Lock()
	defer s.upMu.Unlock()
	if err != nil {
		s.dirty = true
		return err
	}
	s.lastSum, s.lastUpload = sum, time.Now()
	return nil
}

// withdraw tira as abas deste aparelho da nuvem (conta desligada). Ligar de novo as reenvia.
func (s *WorkspaceService) withdraw() {
	s.push.Lock()
	defer s.push.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.engine.PushTabs(ctx, "", nil); err != nil && !errors.Is(err, cloudsync.ErrNoCloud) {
		log.Printf("abas: retirar da nuvem: %v", err)
	}
	s.lastSum = [sha256.Size]byte{}
	s.upMu.Lock()
	s.dirty = true
	s.upMu.Unlock()
}

// lastLines corta o começo do texto numa quebra de linha, para não partir uma sequência VT.
func lastLines(data string, limit int) string {
	if len(data) <= limit {
		return data
	}
	cut := len(data) - limit
	for i := cut; i < len(data); i++ {
		if data[i] == '\n' {
			return data[i+1:]
		}
	}
	return ""
}

func deviceName() string {
	if goruntime.GOOS == "android" {
		return "Celular"
	}
	if name, err := os.Hostname(); err == nil && name != "" {
		return name
	}
	return "Computador"
}

// preferencesChanged: desligar a opção apaga o que estava salvo aqui e na nuvem.
func (s *WorkspaceService) preferencesChanged() {
	if on, _ := s.enabled(); !on {
		s.mu.Lock()
		s.layout = workspace.Layout{}
		_ = s.files.Clear()
		s.mu.Unlock()
	}
	s.touch()
}

// erase acompanha o cofre apagado.
func (s *WorkspaceService) erase() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files.ForgetKey()
	_ = s.files.Clear()
	s.layout, s.remote, s.loaded = workspace.Layout{}, nil, false
}

// shutdown grava as pastas dos shells e tenta um último envio, sem segurar a saída por muito tempo.
func (s *WorkspaceService) shutdown() {
	s.mu.Lock()
	if on, _ := s.enabled(); on && s.loaded && s.refreshCwd() {
		_ = s.files.SaveLayout(s.layout)
	}
	s.mu.Unlock()
	s.upMu.Lock()
	s.stopped = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	dirty := s.dirty
	s.upMu.Unlock()
	if !dirty {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), tabsQuitWait)
	defer cancel()
	if err := s.upload(ctx); err != nil && !errors.Is(err, cloudsync.ErrNoCloud) {
		log.Printf("abas: envio ao sair: %v", err)
	}
}
