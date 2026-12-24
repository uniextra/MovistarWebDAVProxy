package sapi

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"movistar-webdav-proxy/internal/auth"
	"movistar-webdav-proxy/internal/config"
)

type peticion struct{ URI, ContentType, Connection, Range, Body string }

// capturarPeticiones hace las consultas comunes a los dos modos y devuelve lo enviado.
func capturarPeticiones(t *testing.T) map[string]peticion {
	t.Helper()
	t.Setenv("CONFIG_DIR", t.TempDir())
	var mu sync.Mutex
	var last peticion
	client, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		mu.Lock()
		last = peticion{r.URL.RequestURI(), r.Header.Get("Content-Type"), r.Header.Get("Connection"), r.Header.Get("Range"), string(b[:n])}
		mu.Unlock()
		if r.Header.Get("Range") != "" {
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("datos"))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"media":[],"folders":[],"ids":[{"id":5,"status":"U"}]}}`))
	})
	client.mu.Lock()
	client.cfg = config.AccountConfig{Provider: "movistar", AccessToken: "AT", RefreshToken: "RT", JSessionID: "JS", ValidationKey: "VK",
		DeviceID: "fol-AAAAAAAAAAAAAAAAAAAAAA==", LastRefreshDate: time.Now().UnixMilli(), ExpiresIn: "3600"}
	client.mu.Unlock()

	out := map[string]peticion{}
	take := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		out[name] = last
		last = peticion{}
	}
	_, _ = client.GetMediaByIDs([]int64{5})
	take("sincronizar archivos")
	_, _ = client.getMediaByIDs([]string{"5"})
	take("enlace de descarga")
	_, _ = client.GetFoldersByIDs([]int64{5})
	take("carpetas")
	_, _ = client.mediaValidationStatus("5", 7)
	take("validación")
	if rc, err := client.downloadRange(MediaItem{ID: "5", Name: "a.bin", Size: 100, URL: srv.URL + "/sapi/download/file?k=x&validationkey=F"}, 10); err == nil {
		_ = rc.Close()
	}
	take("reanudar descarga")
	auth.SAPILoginOAuth(srv.Client(), srv.URL+"/sapi", "AT", "RT", "fol-AAAAAAAAAAAAAAAAAAAAAA==", "", time.Now().UnixMilli(), "3600")
	take("login")
	out["reintento"] = peticion{URI: client.replaceValidationKey("https://h/sapi/profile/changes?action=get&from=1&type=picture,video&locked=true&validationkey=vieja")}
	return out
}

func compararPeticiones(t *testing.T, want map[string]peticion) {
	t.Helper()
	got := capturarPeticiones(t)
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s:\n  enviado  %+v\n  esperado %+v", name, got[name], w)
		}
	}
}

func TestPeticionesComoLaApp(t *testing.T) {
	t.Setenv("SAPI_CLIENT_PROFILE", "desktop")
	const campos = `"fields":["name","url","creationdate","modificationdate","size","etag","folderid"]`
	media := peticion{"/sapi/media?action=get&validationkey=VK", "application/json", "Keep-Alive", "", `{"data":{` + campos + `,"ids":[5]}}`}
	compararPeticiones(t, map[string]peticion{
		"sincronizar archivos": media,
		"enlace de descarga":   media,
		"carpetas":             {"/sapi/media/folder?action=get&validationkey=VK", "application/json", "Keep-Alive", "", `{"data":{"ids":[5]}}`},
		"validación":           {"/sapi/media?action=get-validation-status&validationkey=VK", "application/json", "Keep-Alive", "", `{"data":{"ids":[{"folder_id":7,"id":5}]}}`},
		"reanudar descarga":    {"/sapi/download/file?k=x&validationkey=F", "", "Keep-Alive", "bytes=10-99", ""},
		"login":                {"/sapi/login/oauth?action=login&responsetime=true", "application/x-www-form-urlencoded; charset=UTF-8", "Keep-Alive", "", ""},
		"reintento":            {URI: "https://h/sapi/profile/changes?action=get&from=1&type=picture,video&locked=true&validationkey=VK"},
	})
}

func peticionesDeSiempre(conn string) map[string]peticion {
	const ct = "application/json;charset=UTF-8"
	return map[string]peticion{
		"sincronizar archivos": {"/sapi/media?action=get&origin=omh,dropbox&validationkey=VK", ct, conn, "", `{"data":{"fields":["name","url","creationdate","modificationdate","size","etag","folderid"],"ids":[5]}}`},
		"enlace de descarga":   {"/sapi/media?action=get&origin=omh,dropbox&validationkey=VK", ct, conn, "", `{"data":{"fields":["name","size","url","etag","folderid","modificationdate"],"ids":["5"]}}`},
		"carpetas":             {"/sapi/media/folder?action=get&validationkey=VK", ct, conn, "", `{"data":{"ids":[5]}}`},
		"validación":           {"/sapi/media?action=get-validation-status&validationkey=VK", ct, conn, "", `{"data":{"ids":[{"folder_id":7,"id":5}]}}`},
		"reanudar descarga":    {"/sapi/download/file?k=x&validationkey=F", "", conn, "bytes=10-", ""},
		"login":                {"/sapi/login/oauth?action=login&responsetime=true", "", "", "", ""},
		"reintento":            {URI: "https://h/sapi/profile/changes?action=get&from=1&locked=true&type=picture%2Cvideo&validationkey=VK"},
	}
}

// El modo web usa el perfil browser: nada de esto debe cambiar en él.
func TestPeticionesPerfilBrowserNoCambian(t *testing.T) {
	t.Setenv("SAPI_CLIENT_PROFILE", "")
	t.Setenv("WEB_SESSION", "true")
	compararPeticiones(t, peticionesDeSiempre("close")) // http plano de la prueba: transporte sin keep-alive
}

func TestPeticionesSinClienteOficialNoCambian(t *testing.T) {
	t.Setenv("SAPI_CLIENT_PROFILE", "desktop")
	t.Setenv("SAPI_OFFICIAL_CLIENT", "false")
	compararPeticiones(t, peticionesDeSiempre("Keep-Alive"))
}
