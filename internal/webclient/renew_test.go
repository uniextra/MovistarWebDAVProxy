package webclient

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestShouldRenew(t *testing.T) {
	now := time.Date(2026, 11, 14, 19, 0, 0, 0, time.UTC)
	exp := now.Add(48 * time.Minute) // caduca dentro de 48 min
	cases := []struct {
		name     string
		expires  time.Time
		lastTry  time.Time
		remember bool
		want     bool
	}{
		{"dentro del margen", exp, time.Time{}, true, true},
		{"sin PLC no se puede", exp, time.Time{}, false, false},
		{"lejos de caducar", now.Add(5 * time.Hour), time.Time{}, true, false},
		{"caducidad desconocida", time.Time{}, time.Time{}, true, false},
		{"ya caducada", now.Add(-time.Minute), time.Time{}, true, true},
		{"intento reciente", exp, now.Add(-3 * time.Minute), true, false},
		{"intento antiguo", exp, now.Add(-11 * time.Minute), true, true},
	}
	for _, c := range cases {
		if got := shouldRenew(now, c.expires, c.lastTry, c.remember, time.Hour, renewRetryAfter); got != c.want {
			t.Errorf("%s: %v, esperado %v", c.name, got, c.want)
		}
	}
}

func TestRenewBefore(t *testing.T) {
	t.Setenv("WEB_SESSION_RENEW_BEFORE", "")
	if d := renewBefore(); d != time.Hour {
		t.Errorf("por defecto %v, esperado 1h", d)
	}
	t.Setenv("WEB_SESSION_RENEW_BEFORE", "90m")
	if d := renewBefore(); d != 90*time.Minute {
		t.Errorf("%v, esperado 90m", d)
	}
	t.Setenv("WEB_SESSION_RENEW_BEFORE", "basura")
	if d := renewBefore(); d != time.Hour {
		t.Errorf("valor inválido: %v, esperado 1h", d)
	}
}

// Si la sesión deja de valer antes de su caducidad (Movistar la invalida en el
// servidor), se renueva con la PLC en el acto, sin esperar a la caducidad.
func TestRenewDue_EarlyInvalidation(t *testing.T) {
	now := time.Date(2026, 11, 16, 8, 15, 0, 0, time.UTC)
	exp := now.Add(23 * time.Hour) // la cookie aún «vale» casi un día
	if renewDue(now, exp, time.Time{}, true, true, time.Hour) {
		t.Error("con sesión válida y lejos de caducar no toca renovar")
	}
	if !renewDue(now, exp, time.Time{}, true, false, time.Hour) {
		t.Error("sin sesión (401) y con PLC debe renovar ya")
	}
	if renewDue(now, exp, time.Time{}, false, false, time.Hour) {
		t.Error("sin PLC no se puede renovar")
	}
	if renewDue(now, exp, now.Add(-30*time.Second), true, false, time.Hour) {
		t.Error("tras un intento reciente hay que esperar")
	}
	if !renewDue(now, time.Time{}, time.Time{}, true, false, time.Hour) {
		t.Error("sin cookie de sesión y con PLC debe renovar")
	}
}

// Con la sesión caída, un intento fallido no deja al proxy 10 minutos sin
// sesión (y con 403 en las descargas): se reintenta al minuto.
func TestRenewDue_RetrySoonerWhenDown(t *testing.T) {
	now := time.Date(2026, 11, 26, 13, 2, 0, 0, time.UTC)
	exp := now.Add(23 * time.Hour)
	if !renewDue(now, exp, now.Add(-70*time.Second), true, false, time.Hour) {
		t.Error("sin sesión, pasado 1 min desde el último intento debe reintentar")
	}
	if renewDue(now, exp, now.Add(-30*time.Second), true, false, time.Hour) {
		t.Error("sin sesión, a los 30 s del último intento aún no toca")
	}
	// La renovación preventiva (sesión aún válida) mantiene los 10 min.
	near := now.Add(30 * time.Minute)
	if renewDue(now, near, now.Add(-2*time.Minute), true, true, time.Hour) {
		t.Error("con sesión válida, tras un intento hace 2 min hay que esperar a los 10")
	}
}

func TestRenewWait(t *testing.T) {
	t.Setenv("WEB_SESSION_RENEW_WAIT", "")
	if d := renewWait(); d != 2*time.Minute {
		t.Errorf("por defecto %v, esperado 2m", d)
	}
	t.Setenv("WEB_SESSION_RENEW_WAIT", "3m")
	if d := renewWait(); d != 3*time.Minute {
		t.Errorf("%v, esperado 3m", d)
	}
}

func TestKickNoBloquea(t *testing.T) {
	s := &Session{kick: make(chan struct{}, 1)}
	s.Kick()
	s.Kick() // el segundo se descarta, no se queda esperando
	var nilKick Session
	nilKick.Kick() // sin canal (sesión de pruebas) tampoco bloquea
}

// El plazo de cada renovación tiene que dejar margen tras la espera: con los dos
// iguales (27/11) el intento se cortaba justo antes de comprobar que había entrado.
func TestRenewTimeoutMayorQueEspera(t *testing.T) {
	for _, v := range []string{"", "90s", "5m"} {
		t.Setenv("WEB_SESSION_RENEW_WAIT", v)
		if renewTimeout() <= renewWait() {
			t.Errorf("WEB_SESSION_RENEW_WAIT=%q: plazo %v no supera la espera %v", v, renewTimeout(), renewWait())
		}
	}
	if renewFirstCheck >= time.Minute {
		t.Error("la primera revisión tras arrancar debe ser antes del minuto")
	}
}

// OnLogin avisa solo cuando la sesión pasa de caída a activa, una vez por vuelta.
func TestOnLoginAvisaAlVolver(t *testing.T) {
	s := &Session{}
	avisos := make(chan struct{}, 4)
	s.OnLogin(func() { avisos <- struct{}{} })
	s.setLoggedIn(false)
	s.setLoggedIn(true) // vuelve: avisa
	s.setLoggedIn(true) // ya estaba activa: no avisa
	select {
	case <-avisos:
	case <-time.After(2 * time.Second):
		t.Fatal("al volver la sesión debía avisar")
	}
	select {
	case <-avisos:
		t.Fatal("solo debía avisar una vez")
	case <-time.After(100 * time.Millisecond):
	}
}

// Una renovación que falla después de borrar JSESSIONID, aunque sea por plazo agotado,
// deja la sesión por caída: si no, renewDue no la reintenta.
func TestRenovacionFallidaDejaLaSesionCaida(t *testing.T) {
	for _, causa := range []error{context.DeadlineExceeded, errSinReentrar} {
		s := &Session{loggedIn: true, remember: true}
		if err := s.renovacionFallida(causa); !errors.Is(err, causa) {
			t.Errorf("se pierde la causa: %v", err)
		}
		if s.LoggedIn() || s.renewFails != 1 {
			t.Errorf("%v: loggedIn=%v, fallos=%d", causa, s.LoggedIn(), s.renewFails)
		}
		now := time.Now()
		if !renewDue(now, time.Time{}, now.Add(-renewRetryDown-time.Second), true, s.LoggedIn(), time.Hour) {
			t.Errorf("%v: debía tocar renovar otra vez", causa)
		}
	}
}
