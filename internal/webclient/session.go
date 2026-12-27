package webclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"movistar-webdav-proxy/internal/logger"
)

// PortalURL es el origen de la web de Movistar Cloud; las llamadas a SAPI se
// ejecutan desde una pestaña abierta en él, igual que las hace la propia web.
const PortalURL = "https://micloud.movistar.es"

// sapiJS replica cómo la web llama a SAPI: cookies de sesión, validationkey en
// la URL y cabecera X-deviceid "web-<huella>". El cuerpo viaja como texto.
// Es una función que se define y se llama en la misma evaluación: antes se definía
// window.__sapi en una y se llamaba en otra, y si la página se recargaba entre las
// dos (03:12 del 4/12) la llamada fallaba con «window.__sapi is not a function».
const sapiJS = `async (method, path, body, ctype, deviceId) => {
  const m = document.cookie.match(/validationKey=([^;]+)/);
  const vk = m ? decodeURIComponent(m[1]) : '';
  const sep = path.includes('?') ? '&' : '?';
  const opts = {method, credentials: 'include', headers: {'Accept': 'application/json', 'X-deviceid': 'web-' + deviceId}, signal: AbortSignal.timeout(85000)};
  if (body !== null) { opts.headers['Content-Type'] = ctype || 'application/json;charset=UTF-8'; opts.body = body; }
  const r = await fetch(path + (vk ? sep + 'validationkey=' + encodeURIComponent(vk) : ''), opts);
  return {status: r.status, ctype: r.headers.get('content-type') || '', body: await r.text()};
}`

// sapiCallTimeout es lo máximo que espera una llamada a SAPI desde la web.
const sapiCallTimeout = 90 * time.Second

// ErrNotLoggedIn indica que la sesión de la web no está iniciada o ha caducado.
var ErrNotLoggedIn = errors.New("sesión web de Movistar Cloud no iniciada o caducada")

// Options configura el Chromium de la sesión.
type Options struct {
	ProfileDir string // perfil persistente (cookies de la sesión)
	ChromePath string // vacío = autodetectar
	NoSandbox  bool   // necesario en contenedores
}

// Session mantiene un Chromium sin pantalla con la sesión de la web iniciada.
type Session struct {
	opts     Options
	deviceID string

	mu          sync.Mutex // protege allocCancel/ctx/cancel y el relanzamiento
	allocCancel context.CancelFunc
	ctx         context.Context
	cancel      context.CancelFunc
	userAgent   string
	launchMu    sync.Mutex // un solo relanzamiento a la vez (si no, quedan Chromium huérfanos)

	stateMu    sync.RWMutex
	loggedIn   bool
	checkedAt  time.Time
	loginSince time.Time // desde cuándo está activa la sesión
	expires    time.Time // caducidad de JSESSIONID (24 h desde el login, la actividad no la alarga)
	remember   bool      // hay cookie PLC ("No cerrar sesión")

	calls chan struct{} // concurrencia de llamadas a SAPI (la web usa 2)

	// renewMu: las llamadas desde la pestaña y la lectura de credenciales lo toman
	// en lectura; la renovación, en escritura. La PLC rota en cada reentrada y si
	// dos peticiones sin JSESSIONID la usan a la vez Movistar la invalida.
	renewMu      sync.RWMutex
	lastRenewAt  time.Time
	lastRenewTry time.Time
	renewFails   int // renovaciones fallidas seguidas (al llegar a renewMaxFails se avisa; nunca se borra la PLC)

	re relogin // inicio de sesión aparte, sin cerrar el actual (relogin.go)

	kick chan struct{} // Kick: despierta a renewLoop antes de su minuto

	onLogin []func() // se llaman cuando la sesión pasa de caída a activa (OnLogin)

	comprobando atomic.Bool // hay una comprobación de sesión en curso (Confirmar)

	recarga recargaUnica // una sola vuelta al portal para todas las llamadas que fallan a la vez

	// Última captura pedida desde /web-login/ y /web-relogin/ (UnixNano): mientras
	// alguien inicia sesión a mano, vigilarPestana no toca la pestaña.
	loginVisto, reloginVisto atomic.Int64
}

// OnLogin registra f para cuando la sesión pase de caída a activa (renovada o
// iniciada a mano). Lo usa el proxy para reanudar el WebDAV al momento.
func (s *Session) OnLogin(f func()) {
	s.stateMu.Lock()
	s.onLogin = append(s.onLogin, f)
	s.stateMu.Unlock()
}

// Response es la respuesta de una llamada a SAPI hecha desde la pestaña.
type Response struct {
	Status      int    `json:"status"`
	ContentType string `json:"ctype"`
	Body        string `json:"body"`
}

// NewSession arranca Chromium con el perfil indicado y abre la web.
func NewSession(opts Options) (*Session, error) {
	if err := os.MkdirAll(opts.ProfileDir, 0o700); err != nil {
		return nil, err
	}
	s := &Session{opts: opts, deviceID: loadDeviceID(opts.ProfileDir), calls: make(chan struct{}, 2), kick: make(chan struct{}, 1)}
	if err := s.start(); err != nil {
		return nil, err
	}
	go s.watchLogin()
	go s.renewLoop()
	go s.vigilarPestana()
	return s, nil
}

// watchLogin comprueba la sesión cada pocos segundos mientras no esté iniciada,
// para detectar enseguida que el usuario ha entrado desde la vista remota.
func (s *Session) watchLogin() {
	for {
		time.Sleep(5 * time.Second)
		if s.LoggedIn() {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		s.CheckLogin(ctx)
		cancel()
	}
}

func (s *Session) start() error {
	chromeDir := filepath.Join(s.opts.ProfileDir, "chrome")
	// Chromium ata SingletonLock/Cookie/Socket al hostname; en Docker cambia en cada
	// contenedor y el perfil quedaría "en uso por otro ordenador". Hay una sola
	// instancia por perfil, así que se limpian al arrancar.
	if stale, _ := filepath.Glob(filepath.Join(chromeDir, "Singleton*")); len(stale) > 0 {
		for _, f := range stale {
			_ = os.Remove(f)
		}
	}

	opts := []chromedp.ExecAllocatorOption{
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Headless,
		chromedp.UserDataDir(chromeDir),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.WindowSize(1280, 900),
		// Menos memoria y procesos (p. ej. en una Raspberry Pi): sin GPU, extensiones
		// ni servicios de Chrome en segundo plano, y como mucho 2 procesos de pestaña.
		// Son las opciones por defecto de chromedp; la web y sus cookies no cambian.
		chromedp.DisableGPU,
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-component-update", true),
		chromedp.Flag("disable-default-apps", true),
		chromedp.Flag("disable-sync", true),
		chromedp.Flag("disable-features", "Translate,MediaRouter,OptimizationHints"),
		chromedp.Flag("renderer-process-limit", "2"),
		chromedp.Flag("mute-audio", true),
		// Su caché va a /tmp, que en Docker es RAM (tmpfs): como mucho 32 MB.
		chromedp.Flag("disk-cache-size", "33554432"),
	}
	if goruntime.GOOS == "linux" {
		// Misma clave de cifrado de cookies en todos los arranques (sin llavero en el servidor).
		opts = append(opts, chromedp.Flag("password-store", "basic"))
	}
	if s.opts.NoSandbox {
		opts = append(opts, chromedp.NoSandbox)
	}
	if s.opts.ChromePath != "" {
		opts = append(opts, chromedp.ExecPath(s.opts.ChromePath))
	}

	actx, acancel := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancel := chromedp.NewContext(actx)
	ua, err := chromedp.Run(ctx, chromedp.Evaluate[string]("navigator.userAgent"))
	if err != nil {
		cancel()
		acancel()
		return fmt.Errorf("arrancar Chromium: %w", err)
	}
	// Sin pantalla, Chromium se anuncia como «HeadlessChrome» y la web de Movistar
	// (o su protección anti-bots) puede quedarse cargando sin mostrar el login. Se
	// relanza con el mismo User-Agent de un Chrome normal.
	if strings.Contains(ua, "HeadlessChrome") {
		ua = strings.ReplaceAll(ua, "HeadlessChrome", "Chrome")
		cancel()
		acancel()
		actx, acancel = chromedp.NewExecAllocator(context.Background(), append(opts, chromedp.UserAgent(ua))...)
		ctx, cancel = chromedp.NewContext(actx)
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(PortalURL+"/")); err != nil {
		cancel()
		acancel()
		return fmt.Errorf("arrancar Chromium: %w", err)
	}

	s.mu.Lock()
	s.allocCancel, s.ctx, s.cancel, s.userAgent = acancel, ctx, cancel, ua
	s.mu.Unlock()
	logger.Log("[WebSession] 🌐 Chromium iniciado (%s)", ua)
	return nil
}

// tab devuelve el contexto de la pestaña, relanzando Chromium si ha muerto.
func (s *Session) tab() (context.Context, error) {
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	if ctx != nil && ctx.Err() == nil {
		return ctx, nil
	}
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	// Otra llamada puede haberlo relanzado mientras se esperaba.
	s.mu.Lock()
	ctx = s.ctx
	s.mu.Unlock()
	if ctx != nil && ctx.Err() == nil {
		return ctx, nil
	}
	logger.Log("[WebSession] ⚠️ Chromium no responde; relanzando...")
	s.Close()
	if err := s.start(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx, nil
}

// relanzar cierra Chromium y abre otro, salvo que colgada ya no sea la pestaña actual
// (otra llamada lo ha relanzado). Con launchMu desde el cierre: si no, una llamada que
// lo relanzara a la vez podría ver cerrado el suyo recién abierto.
func (s *Session) relanzar(colgada context.Context) error {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	s.mu.Lock()
	actual := s.ctx
	s.mu.Unlock()
	if actual != colgada {
		return nil
	}
	s.Close()
	return s.start()
}

// Do ejecuta una llamada a SAPI desde la pestaña de la web. path es la ruta
// (p. ej. "/sapi/media?action=get"); body es nil para peticiones sin cuerpo.
func (s *Session) Do(ctx context.Context, method, path string, body []byte, contentType string) (*Response, error) {
	return s.do(ctx, method, path, body, contentType, false)
}

// accionSesion es lo que una respuesta de SAPI dice del estado de la sesión.
type accionSesion int

const (
	sesionSinCambios accionSesion = iota
	sesionActiva                  // la llamada funcionó: la sesión vale
	sesionCaida                   // la comprobación de sesión recibió 401
	sesionConfirmar               // otra llamada recibió 401: hay que comprobarlo
)

// accionPorRespuesta decide qué hacer con el estado de la sesión tras una llamada.
// Solo un 401 a la propia comprobación de sesión la da por caída: un 401 suelto en
// otra operación (Movistar lo devuelve a veces al crear carpetas o al subir) solo
// pide comprobarla, y los errores (plazos agotados, Chromium ocupado) no dicen nada
// de la sesión. Antes cualquiera de esos casos la marcaba caída unos segundos, y
// mientras tanto se paraban las descargas y el panel decía que no había sesión.
func accionPorRespuesta(status int, comprobacion bool) accionSesion {
	switch {
	case status == 401 && comprobacion:
		return sesionCaida
	case status == 401:
		return sesionConfirmar
	case status > 0 && status < 400:
		return sesionActiva
	}
	return sesionSinCambios
}

func (s *Session) do(ctx context.Context, method, path string, body []byte, contentType string, comprobacion bool) (*Response, error) {
	// La comprobación de sesión no espera turno detrás de las demás llamadas.
	if !comprobacion {
		select {
		case s.calls <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { <-s.calls }()
	}
	s.renewMu.RLock()
	defer s.renewMu.RUnlock()

	tab, err := s.tab()
	if err != nil {
		return nil, err
	}
	inicio := time.Now()
	resp, err := s.eval(tab, method, path, body, contentType)
	if err != nil {
		// La pestaña puede haber salido de micloud (p. ej. redirigida al login):
		// se vuelve al portal y se reintenta una vez. Si otra llamada ya la ha
		// recargado desde que empezó esta, no se recarga de nuevo: cada recarga
		// aborta las llamadas en curso, que al fallar volvían a recargarla (12/12).
		if nerr := s.recarga.hacer(inicio, func() error { return s.volverAlPortal(tab) }); nerr != nil {
			return nil, err
		}
		resp, err = s.eval(tab, method, path, body, contentType)
		if err != nil {
			return nil, err
		}
	}
	switch accionPorRespuesta(resp.Status, comprobacion) {
	case sesionCaida:
		s.setLoggedInPor(false, "Movistar respondió 401 a la comprobación de sesión")
	case sesionConfirmar:
		s.Confirmar(fmt.Sprintf("401 en %s %s", method, rutaSinConsulta(path)))
	case sesionActiva:
		s.setLoggedIn(true)
	}
	return resp, nil
}

func rutaSinConsulta(p string) string {
	if i := strings.IndexByte(p, '?'); i >= 0 {
		return p[:i]
	}
	return p
}

// Confirmar comprueba en segundo plano si la sesión sigue iniciada, tras un aviso
// (un 401 en una subida o en otra llamada). Solo la da por caída si Movistar
// responde 401 a la comprobación. No bloquea y no lanza dos comprobaciones a la vez.
func (s *Session) Confirmar(motivo string) {
	if !s.LoggedIn() || !s.comprobando.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.comprobando.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if !s.CheckLogin(ctx) {
			logger.Log("[WebSession] 🔎 La comprobación tras «%s» confirma que no hay sesión.", motivo)
			s.Kick() // que renewLoop la renueve ya, sin esperar a su minuto
		}
	}()
}

// navegacionTimeout es lo máximo que espera la vuelta al portal antes de reintentar
// una llamada. Sin plazo, una carga de la página que no terminaba dejaba la llamada
// esperando para siempre: el 4/12 un renombrado se quedó así más de dos horas con
// el archivo bloqueado, y rclone recibía 423 cada vez que lo volvía a intentar.
const navegacionTimeout = 30 * time.Second

func (s *Session) volverAlPortal(tab context.Context) error {
	ctx, cancel := context.WithTimeout(tab, navegacionTimeout)
	defer cancel()
	return chromedp.Do(ctx, chromedp.Navigate(PortalURL+"/"))
}

func (s *Session) eval(tab context.Context, method, path string, body []byte, contentType string) (*Response, error) {
	bodyJS := "null"
	if body != nil {
		b, _ := json.Marshal(string(body))
		bodyJS = string(b)
	}
	expr := fmt.Sprintf("(%s)(%q, %q, %s, %q, %q)", sapiJS, method, path, bodyJS, contentType, s.deviceID)
	// Con plazo: si la conexión de la web se queda muerta (p. ej. se fue el cable) la
	// llamada no puede esperar para siempre (la web también corta a los 85 s).
	ctx, cancel := context.WithTimeout(tab, sapiCallTimeout)
	defer cancel()
	r, err := chromedp.Run(ctx, chromedp.Evaluate[Response](expr, chromedp.EvalAwaitPromise))
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Credentials devuelve lo necesario para las subidas directas a upload.*: la
// cabecera Cookie de la sesión y la validationKey.
func (s *Session) Credentials(uploadURL string) (cookieHeader, validationKey string, err error) {
	s.renewMu.RLock()
	defer s.renewMu.RUnlock()
	tab, err := s.tab()
	if err != nil {
		return "", "", err
	}
	res, err := chromedp.Call(tab, network.GetCookies, network.GetCookiesParams{URLs: []string{PortalURL + "/", uploadURL + "/"}})
	if err != nil {
		return "", "", err
	}
	var parts []string
	for _, c := range res.Cookies {
		if c.Name == rememberCookie {
			// Solo la usa la renovación: una subida sin JSESSIONID válida que la
			// llevara reentraría por su cuenta y la gastaría.
			continue
		}
		parts = append(parts, c.Name+"="+c.Value)
		if c.Name == "validationKey" {
			validationKey, _ = url.QueryUnescape(c.Value)
		}
	}
	return strings.Join(parts, "; "), validationKey, nil
}

// CheckLogin consulta a SAPI si la sesión sigue iniciada. Solo cambia el estado si
// Movistar responde: 401 la da por caída y una respuesta correcta por activa. Si la
// consulta no llega a hacerse (plazo agotado, Chromium ocupado), devuelve el último
// estado conocido sin tocarlo. No espera turno detrás de subidas y escaneos: antes, con la cola llena, se agotaba el plazo
// y eso bastaba para marcar la sesión como caída.
func (s *Session) CheckLogin(ctx context.Context) bool {
	r, err := s.do(ctx, "GET", "/sapi/profile/role?action=get", nil, "", true)
	if err != nil {
		return s.LoggedIn()
	}
	return r.Status == 200 || (r.Status != 401 && s.LoggedIn())
}

// LoggedIn devuelve el último estado conocido de la sesión.
func (s *Session) LoggedIn() bool {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.loggedIn
}

func (s *Session) setLoggedIn(v bool) { s.setLoggedInPor(v, "") }

// setLoggedInPor cambia el estado de la sesión; motivo se anota en el registro
// cuando pasa a caída, para saber qué la tiró.
func (s *Session) setLoggedInPor(v bool, motivo string) {
	s.stateMu.Lock()
	if v && (!s.loggedIn || s.loginSince.IsZero()) {
		s.loginSince = time.Now()
	}
	var avisar []func()
	if s.loggedIn != v {
		if v {
			logger.Log("[WebSession] ✔ Sesión web de Movistar Cloud activa.")
			avisar = append(avisar, s.onLogin...)
		} else if motivo != "" {
			logger.Log("[WebSession] ⚠️ Sesión web caducada o no iniciada (%s). Inicia sesión desde el panel.", motivo)
		} else {
			logger.Log("[WebSession] ⚠️ Sesión web caducada o no iniciada. Inicia sesión desde el panel.")
		}
	}
	s.loggedIn = v
	s.checkedAt = time.Now()
	s.stateMu.Unlock()
	for _, f := range avisar {
		go f()
	}
}

// Status resume el estado de la sesión para el panel.
func (s *Session) Status() map[string]interface{} {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	out := map[string]interface{}{"logged_in": s.loggedIn}
	if !s.checkedAt.IsZero() {
		out["checked_at"] = s.checkedAt.Format(time.RFC3339)
	}
	if s.loggedIn && !s.loginSince.IsZero() {
		out["since"] = s.loginSince.Format(time.RFC3339)
	}
	if s.loggedIn && !s.expires.IsZero() {
		out["expires"] = s.expires.Format(time.RFC3339)
	}
	out["remember"] = s.remember
	if !s.lastRenewAt.IsZero() {
		out["renewed_at"] = s.lastRenewAt.Format(time.RFC3339)
	}
	return out
}

// DeviceID es la huella que se envía en X-deviceid ("web-" + DeviceID).
func (s *Session) DeviceID() string { return s.deviceID }

// UserAgent es el del Chromium de la sesión, para las peticiones directas.
func (s *Session) UserAgent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.userAgent
}

// LoginView devuelve la vista remota sobre la pestaña actual, para el panel.
func (s *Session) LoginView() *LoginView {
	return &LoginView{tab: s.tab, LoggedIn: s.LoggedIn, visto: &s.loginVisto}
}

// Close cierra Chromium de forma ordenada para que vuelque las cookies a disco.
func (s *Session) Close() {
	s.mu.Lock()
	ctx, cancel, acancel := s.ctx, s.cancel, s.allocCancel
	s.ctx, s.cancel, s.allocCancel = nil, nil, nil
	s.mu.Unlock()
	if ctx != nil {
		tctx, tcancel := context.WithTimeout(ctx, 20*time.Second)
		_ = chromedp.Cancel(tctx)
		tcancel()
	}
	if cancel != nil {
		cancel()
	}
	if acancel != nil {
		acancel()
	}
}

func loadDeviceID(dir string) string {
	p := filepath.Join(dir, "device-id")
	if b, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(b)) == 32 {
		return string(bytes.TrimSpace(b))
	}
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	id := hex.EncodeToString(buf)
	_ = os.WriteFile(p, []byte(id), 0o600)
	return id
}
