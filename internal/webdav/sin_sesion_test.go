package webdav

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"movistar-webdav-proxy/internal/config"
)

// Sin sesión se rechazan solo las escrituras, con 503 y Retry-After; con sesión, o
// sin comprobación configurada, no se rechaza nada.
func TestRechazarSinSesion(t *testing.T) {
	sinSesion := true
	s := &Server{}
	if s.rechazarSinSesion(httptest.NewRecorder(), "PUT", "/peliculas/x") {
		t.Fatal("sin SetSessionCheck no debe rechazar nada")
	}
	s.SetSessionCheck(func() bool { return sinSesion })

	for _, m := range []string{"PUT", "MKCOL", "MOVE", "COPY", "DELETE", "PROPPATCH"} {
		w := httptest.NewRecorder()
		if !s.rechazarSinSesion(w, m, "/peliculas/x") {
			t.Errorf("%s sin sesión debería rechazarse", m)
			continue
		}
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: código %d, Retry-After %q", m, w.Code, w.Header().Get("Retry-After"))
		}
	}
	for _, m := range []string{"GET", "HEAD", "PROPFIND", "OPTIONS", "LOCK", "UNLOCK"} {
		if s.rechazarSinSesion(httptest.NewRecorder(), m, "/peliculas/x") {
			t.Errorf("%s es lectura: no debe rechazarse sin sesión", m)
		}
	}

	sinSesion = false
	if s.rechazarSinSesion(httptest.NewRecorder(), "PUT", "/peliculas/x") {
		t.Fatal("con sesión no debe rechazarse el PUT")
	}
}

// Sin sesión, quien no se identifica recibe el 401 de siempre (no se le dice que está
// caída) y las sondas de Duplicati, que se quedan en memoria, siguen funcionando.
func TestSinSesionDespuesDeAutenticar(t *testing.T) {
	srv, cleanup := setupTestWebDAVServer(t, config.AuthConfig{Username: "davuser", Password: "davpass"})
	defer cleanup()
	srv.SetSessionCheck(func() bool { return true })

	casos := []struct {
		nombre, ruta, clave string
		want                int
	}{
		{"sin credenciales", "/x.bin", "", http.StatusUnauthorized},
		{"clave errónea", "/x.bin", "mala", http.StatusUnauthorized},
		{"autenticado", "/x.bin", "davpass", http.StatusServiceUnavailable},
		{"sonda de Duplicati", "/duplicati-access-privileges-test.tmp", "davpass", http.StatusCreated},
	}
	for _, c := range casos {
		req := httptest.NewRequest("PUT", c.ruta, strings.NewReader("hola"))
		req.RemoteAddr = "198.51.100.30:12345"
		if c.clave != "" {
			req.SetBasicAuth("davuser", c.clave)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: código %d, se esperaba %d", c.nombre, rec.Code, c.want)
		}
		if c.want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: falta WWW-Authenticate", c.nombre)
		}
	}
}
