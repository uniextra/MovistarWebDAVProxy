package webdav

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"movistar-webdav-proxy/internal/cache"
	"movistar-webdav-proxy/internal/config"
	"movistar-webdav-proxy/internal/sapi"
)

// nubeOficial responde como O2 a lo que pide la app y falla la prueba si el proxy lista
// carpetas o copia en la nube.
func nubeOficial(t *testing.T) (srv *Server, ms *cache.MetadataStore, fallar func(bool), cambios func() int) {
	t.Helper()
	t.Setenv("SAPI_CLIENT_PROFILE", "desktop")
	var mu sync.Mutex
	var n int
	var falla bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case q.Get("action") == "list" || q.Get("folderid") != "" || q.Get("action") == "copy":
			t.Errorf("la app no hace esta petición: %s", r.URL)
		case r.URL.Path == "/sapi/media/folder/root":
			_, _ = io.WriteString(w, `{"data":{"folders":[{"id":100,"name":"/","magic":true}]}}`)
		case r.URL.Path == "/sapi/profile/changes":
			n++
			if falla {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, `{"responsetime":1790000000000,"data":{"file":{"N":[555]},"folder":{"N":[200]}}}`)
		case r.URL.Path == "/sapi/media/folder" && q.Get("action") == "get":
			_, _ = io.WriteString(w, `{"data":{"folders":[{"id":200,"name":"dst","parentid":100}]}}`)
		case r.URL.Path == "/sapi/media" && q.Get("action") == "get":
			_, _ = io.WriteString(w, `{"data":{"media":[{"id":"555","name":"a.bin","size":10,"folderid":100,"modificationdate":"20260101T000000Z"}]}}`)
		default:
			_, _ = io.WriteString(w, `{"data":{}}`)
		}
	}))
	t.Cleanup(mock.Close)
	client, err := sapi.NewClient(config.AccountConfig{Provider: "movistar", AccessToken: "a", RefreshToken: "r", ValidationKey: "vk"})
	if err != nil {
		t.Fatal(err)
	}
	client.SetBaseURLs(mock.URL+"/sapi", mock.URL)
	ms, err = cache.NewMetadataStore(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	srv = NewServerWithAuth(client, config.AuthConfig{AuthDisabled: true})
	srv.SetMetadataStore(ms)
	return srv, ms, func(v bool) { mu.Lock(); falla = v; mu.Unlock() }, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func propfind(srv *Server, p string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PROPFIND", p, nil)
	req.Header.Set("Depth", "1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestListadoOficial_PorCambios(t *testing.T) {
	srv, _, _, cambios := nubeOficial(t)
	rec := propfind(srv, "/")
	if rec.Code != http.StatusMultiStatus || !strings.Contains(rec.Body.String(), "a.bin") || !strings.Contains(rec.Body.String(), "dst") {
		t.Fatalf("PROPFIND / = %d %s", rec.Code, rec.Body.String())
	}
	for range 5 {
		if rec := propfind(srv, "/no-existe"); rec.Code != http.StatusNotFound {
			t.Fatalf("inexistente = %d", rec.Code)
		}
	}
	if n := cambios(); n != 1 {
		t.Errorf("profile/changes %d veces; las búsquedas seguidas comparten una", n)
	}
}

// Sin saber qué hay en la nube no se responde ni «vacío» ni «no existe», ni se escribe.
func TestListadoOficial_SinSincronizar503(t *testing.T) {
	srv, ms, fallar, _ := nubeOficial(t)
	fallar(true)
	for _, m := range []string{"PROPFIND", "GET", "PUT", "DELETE"} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(m, "/a.bin", strings.NewReader("x")))
		if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s = %d, Retry-After %q", m, rec.Code, rec.Header().Get("Retry-After"))
		}
	}
	if ms.HasInitialSync() {
		t.Error("no debía darse por sincronizada")
	}
}

func TestListadoOficial_SinCopiaEnLaNube(t *testing.T) {
	srv, _, _, _ := nubeOficial(t)
	_ = propfind(srv, "/")
	if srv.tryServerCopy(httptest.NewRecorder(), copyReq("/dst/b.bin")) {
		t.Error("COPY debe ir por descarga y subida")
	}
}
