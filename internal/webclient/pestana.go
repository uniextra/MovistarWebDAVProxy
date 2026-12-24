package webclient

import (
	"context"
	"sync"
	"time"

	"github.com/chromedp/chromedp"

	"movistar-webdav-proxy/internal/logger"
)

// Todas las llamadas a la API salen de una pestaña con la web de Movistar abierta. Si
// la propia web la satura (p. ej. al procesar el borrado de miles de archivos, el
// 12/12), ninguna llamada avanza y el proxy entero queda parado varios minutos.

// recargaUnica hace que varias llamadas que fallan a la vez recarguen la pestaña una
// sola vez.
type recargaUnica struct {
	mu     sync.Mutex
	ultima time.Time // cuándo terminó la última recarga
	err    error     // y cómo acabó
}

// hacer ejecuta f salvo que ya haya terminado una recarga después de desde; en ese
// caso devuelve el resultado de aquella.
func (r *recargaUnica) hacer(desde time.Time, f func() error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ultima.After(desde) {
		return r.err
	}
	r.err = f()
	r.ultima = time.Now()
	return r.err
}

const (
	vigiaCada       = 15 * time.Second // cada cuánto se mira si la pestaña contesta
	vigiaPlazo      = 10 * time.Second // lo que se le da para contestar a «1»
	vigiaFallos     = 2                // fallos seguidos para darla por colgada
	vigiaRelanzoMin = 5 * time.Minute  // mínimo entre relanzamientos de Chromium
)

// vigia decide qué hacer según si la pestaña contesta.
type vigia struct {
	fallos int
}

// anotar devuelve true cuando la pestaña lleva vigiaFallos comprobaciones seguidas sin
// contestar (y empieza a contar de nuevo).
func (v *vigia) anotar(contesta bool) bool {
	if contesta {
		v.fallos = 0
		return false
	}
	v.fallos++
	if v.fallos < vigiaFallos {
		return false
	}
	v.fallos = 0
	return true
}

// vigilarPestana recarga la pestaña si deja de contestar y, si ni así responde,
// relanza Chromium (la sesión sigue: las cookies están en el perfil).
func (s *Session) vigilarPestana() {
	var v vigia
	var ultimoRelanzo time.Time
	for {
		time.Sleep(vigiaCada)
		if !s.renewMu.TryRLock() {
			v.fallos = 0 // renovando la sesión: la pestaña no se toca
			continue
		}
		s.mu.Lock()
		tab := s.ctx
		s.mu.Unlock()
		if tab == nil || tab.Err() != nil {
			s.renewMu.RUnlock() // cerrada: la relanza la próxima llamada
			v.fallos = 0
			continue
		}
		inicio := time.Now()
		if !v.anotar(contesta(tab)) {
			s.renewMu.RUnlock()
			continue
		}
		logger.Log("[WebSession] 🧊 La pestaña de Movistar no contesta; se recarga.")
		err := s.recarga.hacer(inicio, func() error { return s.volverAlPortal(tab) })
		ok := err == nil && contesta(tab)
		s.renewMu.RUnlock()
		if ok {
			logger.Log("[WebSession] ✔ La pestaña vuelve a contestar.")
			continue
		}
		if time.Since(ultimoRelanzo) < vigiaRelanzoMin {
			continue
		}
		ultimoRelanzo = time.Now()
		logger.Log("[WebSession] 🔁 La pestaña sigue sin contestar (%v); se relanza Chromium.", err)
		s.Close()
		if _, err := s.tab(); err != nil {
			logger.Log("[WebSession] ❌ No se pudo relanzar Chromium: %v", err)
		}
	}
}

// contesta dice si la página ejecuta algo trivial dentro de plazo.
func contesta(tab context.Context) bool {
	ctx, cancel := context.WithTimeout(tab, vigiaPlazo)
	defer cancel()
	_, err := chromedp.Run(ctx, chromedp.Evaluate[int]("1"))
	return err == nil
}
