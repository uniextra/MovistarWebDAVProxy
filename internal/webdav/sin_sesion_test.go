package webdav

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
