package webdav

import "testing"

// La pausa por arrancar sin sesión se quita sola al volver la sesión; una pausa
// desde el panel, no.
func TestPausaPorFaltaDeSesion(t *testing.T) {
	s := &Server{}
	s.PauseNoSession()
	if s.IsRunning() {
		t.Fatal("debía quedar pausado")
	}
	if !s.ResumeIfPausedNoSession() || !s.IsRunning() {
		t.Fatal("al volver la sesión debía reanudarse")
	}
	if s.ResumeIfPausedNoSession() {
		t.Fatal("no debía reanudarse dos veces")
	}

	s.SetRunning(false) // pausa del usuario desde el panel
	if s.ResumeIfPausedNoSession() || s.IsRunning() {
		t.Fatal("una pausa del usuario no se debe quitar sola")
	}

	s.PauseNoSession()
	s.SetRunning(false) // y luego el usuario la confirma desde el panel
	if s.ResumeIfPausedNoSession() {
		t.Fatal("tras una orden del usuario ya no es una pausa automática")
	}
}
