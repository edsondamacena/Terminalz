package gdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"openterminal/internal/cloudsync"
)

// fakeDrive responde como a API do Drive, com os arquivos na memória (id = "id-" + nome).
type fakeDrive map[string][]byte

func (f fakeDrive) RoundTrip(r *http.Request) (*http.Response, error) {
	respond := func(status int, body []byte) (*http.Response, error) {
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{},
			Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
	}
	name := strings.TrimPrefix(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], "id-")
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/files"):
		q := r.URL.Query().Get("q")
		want := strings.Split(q, "'")[1]
		files := []map[string]string{}
		for n := range f {
			if n == want || strings.Contains(q, "contains") && strings.HasPrefix(n, want) {
				files = append(files, map[string]string{"id": "id-" + n, "name": n})
			}
		}
		body, _ := json.Marshal(map[string]any{"files": files})
		return respond(200, body)
	case r.Method == http.MethodPost:
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		parts := multipart.NewReader(r.Body, params["boundary"])
		p, _ := parts.NextPart()
		var meta struct{ Name string }
		_ = json.NewDecoder(p).Decode(&meta)
		p, _ = parts.NextPart()
		f[meta.Name], _ = io.ReadAll(p)
		return respond(200, []byte(`{"id":"id-`+meta.Name+`"}`))
	}
	if _, ok := f[name]; !ok {
		return respond(404, nil)
	}
	switch r.Method {
	case http.MethodPatch:
		f[name], _ = io.ReadAll(r.Body)
	case http.MethodDelete:
		delete(f, name)
		return respond(204, nil)
	}
	return respond(200, f[name])
}

func TestDriveKeepsVaultAndTabsApart(t *testing.T) {
	ctx, files := context.Background(), fakeDrive{}
	d := NewDrive(Client{}, "")
	d.access, d.expires = "x", time.Now().Add(time.Hour)
	d.http = &http.Client{Transport: files}

	if _, err := d.Download(ctx); !errors.Is(err, cloudsync.ErrNoFile) {
		t.Fatalf("nuvem vazia: %v", err)
	}
	for _, step := range []error{
		d.Upload(ctx, []byte("cofre")),
		d.UploadFile(ctx, "terminalz-tabs-aa.sync", []byte("v1")),
		d.UploadFile(ctx, "terminalz-tabs-aa.sync", []byte("v2")),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	if got, err := d.Download(ctx); err != nil || string(got) != "cofre" {
		t.Fatalf("cofre = %q, %v", got, err)
	}
	names, err := d.ListFiles(ctx, "terminalz-tabs-")
	if err != nil || len(names) != 1 {
		t.Fatalf("lista = %v, %v", names, err)
	}
	if got, err := d.DownloadFile(ctx, names[0]); err != nil || string(got) != "v2" {
		t.Fatalf("abas = %q, %v", got, err)
	}
	for range 2 { // apagar de novo não é erro
		if err := d.DeleteFile(ctx, names[0]); err != nil {
			t.Fatal(err)
		}
	}
	if string(files["openterminal-vault.sync"]) != "cofre" || len(files) != 1 {
		t.Fatalf("sobrou %v", files)
	}
}
