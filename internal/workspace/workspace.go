// Package workspace guarda as abas abertas e o texto de cada terminal entre execuções do app.
// Tudo vai cifrado: a saída de um terminal traz configurações e às vezes senhas. A chave é própria
// (não a de dados do cofre) para o texto continuar sendo salvo com o cofre bloqueado.
package workspace

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"openterminal/internal/vault"
)

const (
	// Dir fica dentro da pasta de dados do app.
	Dir        = "workspace"
	layoutName = "layout"
	suffix     = ".bin"
	// MaxHistory limita o texto de uma aba (a interface já corta por linhas).
	MaxHistory = 8 << 20
	maxPlain   = 64 << 20
)

// Tab é o que basta para recriar uma aba.
type Tab struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"`
	Title  string  `json:"title"`
	HostID *string `json:"hostId"`
	// Shell e Cwd só valem em abas locais; Path, em SFTP.
	Shell string `json:"shell"`
	Cwd   string `json:"cwd"`
	Path  string `json:"path"`
}

type Layout struct {
	Tabs     []Tab  `json:"tabs"`
	ActiveID string `json:"activeId"`
}

// History é o texto do terminal como sequência VT, com o tamanho em que foi gravado.
type History struct {
	Cols    int    `json:"cols"`
	Rows    int    `json:"rows"`
	Data    string `json:"data"`
	SavedAt string `json:"savedAt"`
}

var errNoKey = errors.New("workspace sem chave")

var validID = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

type Store struct {
	dir string
	mu  sync.Mutex
	key []byte
}

func New(dataDir string) *Store { return &Store{dir: filepath.Join(dataDir, Dir)} }

// SetKey recebe a chave depois do primeiro desbloqueio.
func (s *Store) SetKey(key []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.key = append([]byte(nil), key...)
}

func (s *Store) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key != nil
}

// ForgetKey é para o cofre apagado.
func (s *Store) ForgetKey() {
	s.mu.Lock()
	defer s.mu.Unlock()
	vault.Zero(s.key)
	s.key = nil
}

// Clear apaga tudo o que foi salvo.
func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.RemoveAll(s.dir)
}

func (s *Store) Layout() (Layout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var l Layout
	err := s.read(layoutName, &l)
	if errors.Is(err, os.ErrNotExist) {
		return Layout{}, nil
	}
	return l, err
}

// SaveLayout grava a lista e apaga o texto das abas que saíram dela.
func (s *Store) SaveLayout(l Layout) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.write(layoutName, l); err != nil {
		return err
	}
	keep := map[string]bool{layoutName + suffix: true}
	for _, t := range l.Tabs {
		keep[t.ID+suffix] = true
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !keep[e.Name()] && strings.HasSuffix(e.Name(), suffix) {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
	return nil
}

// History devolve vazio quando a aba nunca teve texto salvo.
func (s *Store) History(id string) (History, error) {
	if !validID.MatchString(id) {
		return History{}, os.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var h History
	err := s.read(id, &h)
	if errors.Is(err, os.ErrNotExist) {
		return History{}, nil
	}
	return h, err
}

func (s *Store) SaveHistory(id string, h History) error {
	if !validID.MatchString(id) || len(h.Data) > MaxHistory {
		return os.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write(id, h)
}

func ad(name string) []byte { return []byte("terminalz:workspace:v1|" + name) }

func (s *Store) read(name string, out any) error {
	if s.key == nil {
		return errNoKey
	}
	sealed, err := os.ReadFile(filepath.Join(s.dir, name+suffix))
	if err != nil {
		return err
	}
	packed, err := vault.Unseal(s.key, sealed, ad(name))
	if err != nil {
		return err
	}
	return Unpack(packed, out)
}

// write troca o arquivo de uma vez: um desligamento no meio deixa a versão anterior inteira.
func (s *Store) write(name string, v any) error {
	if s.key == nil {
		return errNoKey
	}
	packed, err := Pack(v)
	if err != nil {
		return err
	}
	sealed, err := vault.Seal(s.key, packed, ad(name))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, "tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(sealed)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, name+suffix))
}

// Pack é JSON com gzip (texto de terminal encolhe umas dez vezes).
func Pack(v any) ([]byte, error) {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if err := json.NewEncoder(z).Encode(v); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func Unpack(packed []byte, out any) error {
	z, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return err
	}
	defer z.Close()
	return json.NewDecoder(io.LimitReader(z, maxPlain)).Decode(out)
}
