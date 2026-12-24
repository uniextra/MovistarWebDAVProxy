package webclient

import "testing"

// Solo un 401 a la comprobación de sesión la da por caída; un 401 en otra llamada
// pide comprobarla, y nada más (fallo del 30/11: la sesión «caía» y volvía sola).
func TestAccionPorRespuesta(t *testing.T) {
	casos := []struct {
		status       int
		comprobacion bool
		quiere       accionSesion
	}{
		{401, true, sesionCaida},
		{401, false, sesionConfirmar},
		{200, true, sesionActiva},
		{201, false, sesionActiva},
		{302, false, sesionActiva},
		{403, false, sesionSinCambios},
		{403, true, sesionSinCambios},
		{404, false, sesionSinCambios},
		{500, true, sesionSinCambios},
		{503, false, sesionSinCambios},
		{0, true, sesionSinCambios},
	}
	for _, c := range casos {
		if got := accionPorRespuesta(c.status, c.comprobacion); got != c.quiere {
			t.Errorf("accionPorRespuesta(%d, %v) = %d; se esperaba %d", c.status, c.comprobacion, got, c.quiere)
		}
	}
}

func TestRutaSinConsulta(t *testing.T) {
	if got := rutaSinConsulta("/sapi/media/folder?action=save&validationkey=x"); got != "/sapi/media/folder" {
		t.Errorf("rutaSinConsulta = %q", got)
	}
	if got := rutaSinConsulta("/sapi/profile"); got != "/sapi/profile" {
		t.Errorf("rutaSinConsulta = %q", got)
	}
}

// Sin sesión no hay nada que confirmar: Confirmar vuelve enseguida sin lanzar nada.
func TestConfirmarSinSesionNoHaceNada(t *testing.T) {
	s := &Session{}
	s.Confirmar("prueba")
	if s.comprobando.Load() {
		t.Fatal("Confirmar lanzó una comprobación sin sesión iniciada")
	}
}

// Con una comprobación ya en curso, otro aviso no lanza una segunda.
func TestConfirmarNoDuplica(t *testing.T) {
	s := &Session{loggedIn: true}
	s.comprobando.Store(true)
	s.Confirmar("prueba")
	if !s.comprobando.Load() {
		t.Fatal("Confirmar tocó la comprobación en curso")
	}
}

// setLoggedInPor con motivo cambia el estado igual que setLoggedIn.
func TestSetLoggedInPor(t *testing.T) {
	s := &Session{loggedIn: true}
	s.setLoggedInPor(false, "prueba")
	if s.LoggedIn() {
		t.Fatal("sigue activa tras setLoggedInPor(false)")
	}
	s.setLoggedIn(true)
	if !s.LoggedIn() {
		t.Fatal("no vuelve a activa")
	}
}
