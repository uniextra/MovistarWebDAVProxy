package sapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
		"carpetas":             {"/sapi/media/folder?action=get&validationkey=VK", "application/json", "Keep-Alive", "", `{"data":{` + campos + `,"ids":[5]}}`},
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

// Si O2 omite parentid al pedir fields, las carpetas se repiten sin ellos y ya no se
// vuelven a pedir así: sin parentid acabarían colgando de la raíz.
func TestCarpetasSinParentidSeRepitenSinFields(t *testing.T) {
	t.Setenv("SAPI_CLIENT_PROFILE", "desktop")
	var conFields, sinFields int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(b), "fields") {
			conFields++
			_, _ = io.WriteString(w, `{"data":{"folders":[{"id":5,"name":"a"}]}}`)
			return
		}
		sinFields++
		_, _ = io.WriteString(w, `{"data":{"folders":[{"id":5,"name":"a","parentid":1}]}}`)
	}))
	defer srv.Close()
	c := newDesktopTestClient(t, srv.URL, time.Now().UnixMilli())
	for range 2 {
		got, err := c.GetFoldersByIDs([]int64{5})
		if err != nil || len(got) != 1 || got[0].ParentID != 1 {
			t.Fatalf("carpetas = %+v, %v", got, err)
		}
	}
	if conFields != 1 || sinFields != 2 {
		t.Errorf("con fields %d (esperado 1), sin fields %d (esperado 2)", conFields, sinFields)
	}
}

// Renovar la sesión como la app: la fecha real aunque haya vencido, y la hora de la
// respuesta como fecha nueva.
func TestLoginOficialMandaLaFechaReal(t *testing.T) {
	t.Setenv("SAPI_CLIENT_PROFILE", "desktop")
	old := time.Now().Add(-2 * time.Hour).UnixMilli()
	var sent float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sapi/login/oauth" {
			t.Errorf("petición inesperada: %s", r.URL.Path)
		}
		sent, _ = decodeOAuthHeader(t, r.Header.Get("Authorization"))["lastrefreshdate"].(float64)
		http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "nueva", Path: "/"})
		_, _ = io.WriteString(w, `{"data":{"validationkey":"VK2"}}`)
	}))
	defer srv.Close()
	c := newDesktopTestClient(t, srv.URL, old)
	if !c.RefreshSession() {
		t.Fatal("RefreshSession = false")
	}
	if int64(sent) != old {
		t.Errorf("fecha enviada %d, esperada la real %d", int64(sent), old)
	}
	if cfg := c.GetConfig(); cfg.JSessionID != "nueva" || time.Since(time.UnixMilli(cfg.LastRefreshDate)) > time.Minute {
		t.Errorf("sesión no renovada: fecha %d", cfg.LastRefreshDate)
	}
}
