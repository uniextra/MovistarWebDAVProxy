package webclient

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Varias llamadas que empezaron antes y fallan a la vez recargan una sola vez.
func TestRecargaUnicaCompartida(t *testing.T) {
	var r recargaUnica
	var n atomic.Int32
	desde := time.Now()
	time.Sleep(time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.hacer(desde, func() error { n.Add(1); time.Sleep(20 * time.Millisecond); return nil }); err != nil {
				t.Errorf("hacer: %v", err)
			}
		}()
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("recargas = %d; se esperaba 1", n.Load())
	}
}

// Una llamada posterior a la última recarga sí la vuelve a hacer, y el error de una
// recarga compartida llega a todas.
func TestRecargaUnicaNuevaYError(t *testing.T) {
	var r recargaUnica
	antes := time.Now()
	time.Sleep(time.Millisecond)
	fallo := errors.New("no carga")
	_ = r.hacer(antes, func() error { return fallo })
	if err := r.hacer(antes, func() error { t.Error("no debía recargar"); return nil }); !errors.Is(err, fallo) {
		t.Fatalf("err = %v", err)
	}
	time.Sleep(time.Millisecond)
	hecho := false
	if err := r.hacer(time.Now(), func() error { hecho = true; return nil }); err != nil || !hecho {
		t.Fatalf("no recargó de nuevo (%v)", err)
	}
}

func TestVigia(t *testing.T) {
	var v vigia
	if v.anotar(false) || v.anotar(true) || v.anotar(false) {
		t.Fatal("un fallo suelto no debe recargar")
	}
	if !v.anotar(false) {
		t.Fatal("dos seguidos sí")
	}
	if v.anotar(false) {
		t.Fatal("tras actuar empieza de cero")
	}
}

// Mientras alguien inicia sesión a mano la pestaña no se toca; en cuanto termina o deja
// la página, la vigilancia sigue.
func TestIniciandoSesion(t *testing.T) {
	now := time.Now()
	hace := func(d time.Duration) int64 { return now.Add(-d).UnixNano() }
	casos := []struct {
		nombre         string
		sesion         bool
		login, relogin int64
		adoptada       time.Time
		want           bool
	}{
		{nombre: "nadie"},
		{nombre: "web-login abierta sin sesión", login: hace(time.Second), want: true},
		{nombre: "web-login abierta ya con sesión", sesion: true, login: hace(time.Second)},
		{nombre: "web-login abandonada", login: hace(2 * time.Minute)},
		{nombre: "web-relogin con la sesión actual en uso", sesion: true, relogin: hace(time.Second), want: true},
		{nombre: "web-relogin terminada", sesion: true, relogin: hace(time.Second), adoptada: now},
	}
	for _, c := range casos {
		s := &Session{loggedIn: c.sesion}
		s.loginVisto.Store(c.login)
		s.reloginVisto.Store(c.relogin)
		s.re.adopted = c.adoptada
		if got := s.iniciandoSesion(now); got != c.want {
			t.Errorf("%s: %v, se esperaba %v", c.nombre, got, c.want)
		}
	}
}

// Si otra llamada ya ha relanzado Chromium, el vigilante no cierra el nuevo.
func TestRelanzarRespetaUnChromiumNuevo(t *testing.T) {
	colgada, cancel := context.WithCancel(context.Background())
	defer cancel()
	nueva, cancelNueva := context.WithCancel(context.Background())
	defer cancelNueva()
	s := &Session{ctx: nueva, cancel: cancelNueva}
	if err := s.relanzar(colgada); err != nil {
		t.Fatal(err)
	}
	if s.ctx != nueva || nueva.Err() != nil {
		t.Fatal("no debía cerrar la pestaña nueva")
	}
}
