package webdav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/webdav"

	"movistar-webdav-proxy/internal/cache"
	"movistar-webdav-proxy/internal/config"
	"movistar-webdav-proxy/internal/logger"
	"movistar-webdav-proxy/internal/sapi"
)

var (
	// Cuotas que ya traiga la respuesta (p. ej. el rclone interno, que sin datos
	// anuncia 1 PiB libre): se sustituyen por las de la cuenta.
	anyQuotaRegex   = regexp.MustCompile(`(?is)<[dD]:quota-(available|used)-bytes>[^<]*</[dD]:quota-(available|used)-bytes>`)
	emptyQuotaRegex = regexp.MustCompile(`(?i)<[dD]:quota-(available|used)-bytes(\s*/>|>\s*</[dD]:quota-(available|used)-bytes>)`)
	empty404Regex   = regexp.MustCompile(`(?i)<[dD]:propstat>\s*<[dD]:prop>\s*</[dD]:prop>\s*<[dD]:status>HTTP/1\.1 404 Not Found</[dD]:status>\s*</[dD]:propstat>`)
	re200Upper      = regexp.MustCompile(`(?i)</D:prop>\s*<D:status>HTTP/1\.1 200 OK</D:status>`)
	re200Lower      = regexp.MustCompile(`(?i)</d:prop>\s*<d:status>HTTP/1\.1 200 OK</d:status>`)
	reRespUpper     = regexp.MustCompile(`(?i)</D:response>`)
	reRespLower     = regexp.MustCompile(`(?i)</d:response>`)
	reResponseTag   = regexp.MustCompile(`(?i)<[dD]:response[\s>]`)
)

type loggingResponseWriter struct {
	http.ResponseWriter
	statusCode        int
	bytesWritten      int64
	propfindResponses int
	isPropfind        bool
}

func (lw *loggingResponseWriter) WriteHeader(code int) {
	lw.statusCode = code
	lw.ResponseWriter.WriteHeader(code)
}

func (lw *loggingResponseWriter) Write(p []byte) (int, error) {
	if lw.statusCode == 0 {
		lw.statusCode = http.StatusOK
	}
	n, err := lw.ResponseWriter.Write(p)
	lw.bytesWritten += int64(n)
	if lw.isPropfind && len(p) > 0 {
		matches := reResponseTag.FindAllIndex(p, -1)
		lw.propfindResponses += len(matches)
	}
	return n, err
}

func (lw *loggingResponseWriter) Flush() {
	if f, ok := lw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// bufferedResponse permite inspeccionar la respuesta de x/net/webdav, que
// devuelve 405 ante cualquier error de RemoveAll, y convertir un fallo de
// renovación transitoria de SAPI en un 503 reintentable.
type bufferedResponse struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(code int) {
	if b.code == 0 {
		b.code = code
	}
}

func (b *bufferedResponse) Write(p []byte) (int, error) {
	if b.code == 0 {
		b.code = http.StatusOK
	}
	return b.body.Write(p)
}

const (
	browserLoginPath    = "/__login"
	browserLogoutPath   = "/__logout"
	browserStaticPrefix = "/__static/"
	browserFaviconPath  = "/favicon.ico"
)

// BrowserAuth permite compartir la sesión web y el formulario de login del
// panel WebUI (:5000) con la vista web integrada en el servidor WebDAV (:5050).
type BrowserAuth struct {
	ValidateCookie func(r *http.Request) bool
	HandleLogin    http.HandlerFunc
	HandleLogout   http.HandlerFunc
	HandleStatic   http.Handler
	HandleFavicon  http.HandlerFunc
}

type Server struct {
	handler        *webdav.Handler
	fs             *MovistarFS
	lockSys        *resilientLockSystem
	running        atomic.Bool
	authCfg        config.AuthConfig
	rateLimiter    *config.AuthRateLimiter
	ntlmAuth       *config.NTLMAuthenticator
	browserAuth    *BrowserAuth
	connIDs        map[net.Conn]string // conexión TCP -> id, para ligar la auth NTLM a la conexión real
	connMu         sync.Mutex
	activeWG       sync.WaitGroup
	duplicatiStore *DuplicatiProbeStore

	pausedNoSession atomic.Bool  // pausado solo porque arrancó sin sesión (PauseNoSession)
	sinSesion       func() bool  // true si la sesión de Movistar está caída (SetSessionCheck)
	avisoSinSesion  atomic.Int64 // último aviso en el registro de escrituras rechazadas
}

// SetBrowserAuth enlaza la autenticación por sesión web compartida con el panel WebUI.
func (s *Server) SetBrowserAuth(ba *BrowserAuth) {
	if s != nil {
		s.browserAuth = ba
	}
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, "PROPFIND":
		return false
	default:
		return true
	}
}

func isSameOriginBrowserRequest(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	fwdHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if origin != "" {
		if strings.EqualFold(origin, "null") {
			return false
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return false
		}
		return strings.EqualFold(u.Host, r.Host) || (fwdHost != "" && strings.EqualFold(u.Host, fwdHost))
	}
	referer := strings.TrimSpace(r.Header.Get("Referer"))
	if referer != "" {
		if u, err := url.Parse(referer); err == nil && u.Host != "" {
			return strings.EqualFold(u.Host, r.Host) || (fwdHost != "" && strings.EqualFold(u.Host, fwdHost))
		}
	}
	return true
}

// connSeq genera un identificador único por cada conexión TCP aceptada.
var connSeq atomic.Uint64

type connIDKey struct{}

// WithConnID guarda el identificador de conexión en el contexto de la petición.
func WithConnID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, connIDKey{}, id)
}

func connIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(connIDKey{}).(string)
	return id
}

func NewServer(client *sapi.Client, metaStores ...*cache.MetadataStore) *Server {
	return NewServerWithAuth(client, config.LoadWebDAVAuthConfig(), metaStores...)
}

func NewServerWithAuth(client *sapi.Client, authCfg config.AuthConfig, metaStores ...*cache.MetadataStore) *Server {
	fs := NewMovistarFS(client, metaStores...)
	s := &Server{
		fs:             fs,
		authCfg:        authCfg,
		rateLimiter:    config.NewAuthRateLimiter(10, time.Minute),
		connIDs:        make(map[net.Conn]string),
		ntlmAuth:       config.NewNTLMAuthenticator(),
		duplicatiStore: fs.getDuplicatiStore(),
	}
	lockSys := newResilientLockSystem()
	s.lockSys = lockSys
	h := &webdav.Handler{
		FileSystem: fs,
		LockSystem: lockSys,
		Logger: func(r *http.Request, err error) {
			if err != nil && !errors.Is(err, ErrUploadTooLarge) && !errors.Is(err, ErrUploadUnsupported) && !isExpectedNotFound(r.Method, err) {
				logger.Log("[WebDAV] ❌ Error en %s %s: %v", r.Method, r.URL.Path, err)
				noteRequestError(r.Method, err, time.Now())
			}
		},
	}
	s.handler = h
	s.running.Store(true)
	return s
}

func (s *Server) getDuplicatiStore() *DuplicatiProbeStore {
	if s != nil && s.duplicatiStore != nil {
		return s.duplicatiStore
	}
	return globalDuplicatiStore
}

func isWindowsClient(r *http.Request) bool {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	return strings.Contains(ua, "microsoft-webdav-miniredir") ||
		strings.Contains(ua, "davclnt") ||
		strings.Contains(ua, "windows") ||
		strings.Contains(ua, "winhttp")
}

func (s *Server) shouldOfferNTLM(r *http.Request) bool {
	if s.authCfg.Password == "" {
		return false
	}
	ntlmEnv := strings.ToLower(strings.TrimSpace(os.Getenv("WEBDAV_NTLM")))
	if ntlmEnv == "false" || ntlmEnv == "0" || ntlmEnv == "no" || ntlmEnv == "disabled" {
		return false
	}
	if ntlmEnv == "true" || ntlmEnv == "always" || ntlmEnv == "1" {
		return true
	}
	// "auto" (por defecto): solo a clientes Windows nativos o que ya envíen NTLM
	return isWindowsClient(r) || config.IsNTLMHeader(r.Header.Get("Authorization"))
}

func (s *Server) InvalidateCache() {
	if s.fs != nil {
		s.fs.InvalidateCache(0)
	}
}

func (s *Server) MetadataStore() *cache.MetadataStore {
	if s == nil || s.fs == nil {
		return nil
	}
	return s.fs.MetadataStore()
}

func (s *Server) SetMetadataStore(ms *cache.MetadataStore) {
	if s == nil || s.fs == nil {
		return
	}
	s.fs.SetMetadataStore(ms)
}

func (s *Server) FS() *MovistarFS {
	if s == nil {
		return nil
	}
	return s.fs
}

func (s *Server) ResolvePath(rawPath string) (*sapi.FolderItem, *sapi.MediaItem, bool, error) {
	if s == nil || s.fs == nil {
		return nil, nil, false, errors.New("webdav server or fs not initialized")
	}
	return s.fs.ResolvePath(rawPath)
}

func (s *Server) GetStorageSpace() *sapi.StorageSpace {
	if s.fs != nil {
		return s.fs.GetStorageSpace()
	}
	return nil
}

func (s *Server) GetCachedStorageSpace() *sapi.StorageSpace {
	if s.fs != nil {
		return s.fs.GetCachedStorageSpace()
	}
	return nil
}

func (s *Server) IsRunning() bool {
	return s.running.Load()
}

// SetRunning inicia o pausa el WebDAV por orden del usuario (panel); desde entonces se
// anula la pausa automática por falta de sesión.
func (s *Server) SetRunning(r bool) {
	s.pausedNoSession.Store(false)
	s.running.Store(r)
}

// PauseNoSession pausa el WebDAV porque el proxy arrancó sin sesión. A diferencia de
// una pausa desde el panel, ResumeIfPausedNoSession la quita sola al volver la sesión.
func (s *Server) PauseNoSession() {
	s.running.Store(false)
	s.pausedNoSession.Store(true)
}

// ResumeIfPausedNoSession reanuda el WebDAV si estaba pausado solo por falta de sesión
// (no si lo pausó el usuario). Devuelve si lo ha reanudado. Antes había que pulsar
// "Iniciar" en el panel aunque la sesión ya hubiera vuelto (27/11: 13 min caído).
func (s *Server) ResumeIfPausedNoSession() bool {
	if !s.pausedNoSession.CompareAndSwap(true, false) {
		return false
	}
	s.running.Store(true)
	return true
}

// SetSessionCheck indica cómo saber si la sesión de Movistar está caída. Mientras lo
// esté, las escrituras se rechazan al momento con 503 (ver rechazarSinSesion).
func (s *Server) SetSessionCheck(sinSesion func() bool) { s.sinSesion = sinSesion }

// esEscritura: métodos WebDAV que cambian algo en la nube.
func esEscritura(method string) bool {
	switch method {
	case "PUT", "MKCOL", "MOVE", "COPY", "DELETE", "PROPPATCH":
		return true
	}
	return false
}

// rechazarSinSesion: con la sesión caída, una escritura no puede salir bien y solo
// sirve para machacar a Movistar (el 03/12, 1.442 subidas con 401 en 10 minutos). Se
// responde 503 con Retry-After sin tocar la nube; los clientes como rclone
// reintentan solos y las escrituras vuelven en cuanto vuelve la sesión. Las lecturas
// siguen (los listados salen de la base de datos).
func (s *Server) rechazarSinSesion(w http.ResponseWriter, method, urlPath string) bool {
	if s.sinSesion == nil || !esEscritura(method) || !s.sinSesion() {
		return false
	}
	now, ultimo := time.Now().Unix(), s.avisoSinSesion.Load()
	if now-ultimo >= 60 && s.avisoSinSesion.CompareAndSwap(ultimo, now) {
		logger.Log("[WebDAV] ⏸ Sin sesión de Movistar: se rechazan las escrituras (503) hasta que vuelva (p. ej. %s %s).", method, logName(urlPath))
	}
	w.Header().Set("Retry-After", "60")
	http.Error(w, "Sin sesión de Movistar Cloud; reinténtalo más tarde", http.StatusServiceUnavailable)
	return true
}

// WaitActiveUploads espera a que finalicen las transferencias PUT activas antes de apagar.
func (s *Server) WaitActiveUploads(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		s.activeWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// ConnContext asigna un identificador único a cada conexión TCP entrante y lo guarda
// en el contexto, de modo que la autenticación NTLM quede ligada a la conexión real y
// no a su par IP:puerto (reutilizable). Se pasa a http.Server.ConnContext.
func (s *Server) ConnContext(ctx context.Context, c net.Conn) context.Context {
	id := strconv.FormatUint(connSeq.Add(1), 10)
	s.connMu.Lock()
	s.connIDs[c] = id
	s.connMu.Unlock()
	return WithConnID(ctx, id)
}

// ConnState invalida la autenticación NTLM de una conexión cuando se cierra, para que
// su identidad no pueda heredarse. Se pasa a http.Server.ConnState.
func (s *Server) ConnState(c net.Conn, state http.ConnState) {
	if state != http.StateClosed && state != http.StateHijacked {
		return
	}
	s.connMu.Lock()
	id := s.connIDs[c]
	delete(s.connIDs, c)
	s.connMu.Unlock()
	if id != "" {
		s.ntlmAuth.InvalidateConn(id)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	clientIP := config.ExtractClientIP(r)
	method := r.Method
	urlPath := r.URL.Path
	isPropfind := method == "PROPFIND"

	var propfindReqBody []byte
	if isPropfind && r.Body != nil {
		bodyBuf := make([]byte, 2048)
		n, _ := io.ReadFull(r.Body, bodyBuf)
		if n > 0 {
			propfindReqBody = bodyBuf[:n]
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(propfindReqBody), r.Body))
		}
	}

	lw := &loggingResponseWriter{
		ResponseWriter: w,
		isPropfind:     isPropfind,
	}

	defer func() {
		dur := time.Since(start)
		code := lw.statusCode
		if code == 0 {
			code = http.StatusOK
		}
		depth := r.Header.Get("Depth")
		if depth == "" {
			depth = "-"
		}
		if isPropfind {
			logger.Log("[WebDAV] ⚡ %s -> %s %s [Depth: %s] => %d (%d responses, %d bytes, %v)",
				clientIP, method, logName(urlPath), depth, code, lw.propfindResponses, lw.bytesWritten, dur)
		} else {
			logger.Log("[WebDAV] ⚡ %s -> %s %s => %d (%d bytes, %v)",
				clientIP, method, logName(urlPath), code, lw.bytesWritten, dur)
		}

		// Una subida fallida se apunta en la copia del cliente a la que pertenece (si
		// alguna informa por ClientCopyPath), para desglosarla en su aviso.
		if method == "PUT" && code >= 400 && code != http.StatusUnauthorized {
			RecordUploadFailure(urlPath, fmt.Sprintf("%d %s", code, http.StatusText(code)))
		}

		if code == http.StatusNotFound && (method == "PROPFIND" || method == "GET") && logger.IsDebugEnabled() {
			if isPropfind {
				logger.Log("[WebDAV][DEBUG] 404 Not Found en %s %s | Requested Props: %s", method, urlPath, string(propfindReqBody))
			} else {
				logger.Log("[WebDAV][DEBUG] 404 Not Found en %s %s", method, urlPath)
			}
		}
	}()

	if !s.IsRunning() {
		http.Error(lw, "WebDAV Server Paused", http.StatusServiceUnavailable)
		return
	}

	// Informar al cliente Windows que es un servidor WebDAV oficial.
	// Nota: Windows WebClient (Mini-Redirector) envía OPTIONS sin credenciales
	// durante el descubrimiento inicial de la unidad de red antes de enviar Basic Auth.
	if method == "OPTIONS" {
		lw.Header().Set("MS-Author-Via", "DAV")
	}

	// 0. Rutas reservadas para compartir el login/logout web y estáticos del Dashboard (:5000 -> :5050)
	if s.browserAuth != nil {
		if urlPath == browserLoginPath && s.browserAuth.HandleLogin != nil {
			s.browserAuth.HandleLogin(lw, r)
			return
		}
		if urlPath == browserLogoutPath && s.browserAuth.HandleLogout != nil {
			s.browserAuth.HandleLogout(lw, r)
			return
		}
		if strings.HasPrefix(urlPath, browserStaticPrefix) && s.browserAuth.HandleStatic != nil {
			s.browserAuth.HandleStatic.ServeHTTP(lw, r)
			return
		}
		if urlPath == browserFaviconPath && s.browserAuth.HandleFavicon != nil {
			s.browserAuth.HandleFavicon(lw, r)
			return
		}
	}

	// 1. Validación por cookie compartida del Dashboard, Basic Auth o NTLMv2
	if s.authCfg.IsEnabled() {
		cookieAuthed := s.browserAuth != nil && s.browserAuth.ValidateCookie != nil && s.browserAuth.ValidateCookie(r)
		if cookieAuthed {
			if isMutatingMethod(method) && !isSameOriginBrowserRequest(r) {
				http.Error(lw, "Forbidden (CSRF)", http.StatusForbidden)
				return
			}
		} else {
			authHeader := r.Header.Get("Authorization")
			// Identidad de la conexión TCP real (no el par IP:puerto) y si la petición
			// llega a través de un proxy inverso de confianza. La autenticación NTLM es
			// por conexión; tras un proxy que agrupa conexiones upstream no puede confiarse.
			connKey := connIDFromContext(r.Context())
			viaTrustedProxy := config.RemoteIsTrustedProxy(r)
			if config.IsNTLMHeader(authHeader) {
				if s.rateLimiter.IsBlocked(clientIP) {
					logger.Log("[WebDAV] 🚫 IP bloqueada temporalmente por exceso de fallos de autenticación: %s", clientIP)
					http.Error(lw, "Too Many Authentication Failures", http.StatusTooManyRequests)
					return
				}
				challenge, isType1, ntlmUser, ok := s.ntlmAuth.HandleHandshake(connKey, clientIP, authHeader, s.authCfg)
				if isType1 {
					drainSmallAuthBody(r)
					lw.Header().Set("WWW-Authenticate", challenge)
					http.Error(lw, "Unauthorized", http.StatusUnauthorized)
					return
				}
				if !ok {
					drainSmallAuthBody(r)
					if ntlmUser != "" {
						s.rateLimiter.RecordFailure(clientIP)
						logger.Log("[WebDAV] 🔒 Intento de acceso NTLM fallido desde %s (usuario: %s)", clientIP, logger.Mask(ntlmUser))
					}
					lw.Header().Set("WWW-Authenticate", `Basic realm="WebDAV"`)
					if s.shouldOfferNTLM(r) {
						lw.Header().Add("WWW-Authenticate", "NTLM")
					}
					http.Error(lw, "Unauthorized", http.StatusUnauthorized)
					return
				}
				s.rateLimiter.Reset(clientIP)
			} else {
				rawUser, cleanUser, pass, hasAuth := config.ParseBasicAuthHeader(authHeader)
				connAuthed := false
				if !hasAuth && !viaTrustedProxy && connKey != "" && s.ntlmAuth != nil {
					_, connAuthed = s.ntlmAuth.IsConnAuthenticated(connKey)
				}
				if !connAuthed && (method != "OPTIONS" || hasAuth) {
					if s.rateLimiter.IsBlocked(clientIP) {
						logger.Log("[WebDAV] 🚫 IP bloqueada temporalmente por exceso de fallos de autenticación: %s", clientIP)
						http.Error(lw, "Too Many Authentication Failures", http.StatusTooManyRequests)
						return
					}
					if !hasAuth || !s.authCfg.Validate(cleanUser, pass) {
						// Si entra desde un navegador sin credenciales, redirigimos al login web
						// del Dashboard en vez de provocar el diálogo Basic Auth del navegador.
						if !hasAuth && s.browserAuth != nil && s.browserAuth.HandleLogin != nil &&
							(method == http.MethodGet || method == http.MethodHead) &&
							strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") {
							next := path.Clean("/" + urlPath)
							if next == "" || next == "." {
								next = "/"
							}
							http.Redirect(lw, r, browserLoginPath+"?next="+url.QueryEscape(next), http.StatusSeeOther)
							return
						}
						drainSmallAuthBody(r)
						if hasAuth && (rawUser != "" || pass != "") {
							s.rateLimiter.RecordFailure(clientIP)
							logger.Log("[WebDAV] 🔒 Intento de acceso fallido desde %s (usuario: %s, %s)", clientIP, logger.Mask(rawUser), config.DescribeCredentialShape(rawUser, pass))
						}
						lw.Header().Set("WWW-Authenticate", `Basic realm="WebDAV"`)
						if s.shouldOfferNTLM(r) {
							lw.Header().Add("WWW-Authenticate", "NTLM")
						}
						http.Error(lw, "Unauthorized", http.StatusUnauthorized)
						return
					}
					s.rateLimiter.Reset(clientIP)
				}
			}
		}
	}

	// Eliminar la cabecera Authorization tras validarla para que x/net/webdav la procese limpiamente
	r.Header.Del("Authorization")

	// Informe de una copia que hace un cliente con rclone (no es una ruta de la nube).
	if r.URL.Path == ClientCopyPath {
		handleClientCopyReport(lw, r)
		return
	}

	// Interceptar sondas de prueba de Duplicati (duplicati-access-privileges-test.tmp)
	// para absorberlas completamente en memoria sin enviar extensiones .tmp a Telefónica SAPI
	if s.handleDuplicatiProbe(lw, r, urlPath) {
		return
	}

	// Nombres de más de 255 caracteres: Movistar Cloud los recortaría sin avisar.
	if rejectLongNames(lw, r) {
		return
	}

	// Política de acceso HTTP sobre la carpeta virtual de la Galería.
	if s.guardGalleryRequest(lw, r, method, urlPath) {
		return
	}

	// 1b. Bloqueo del cortafuegos de O2 (waf_breaker.go): mientras dure la pausa, las
	// escrituras que necesitan el servidor bloqueado se rechazan con 503 + Retry-After sin
	// llamar a O2. Antes llegaban al cliente como 409/500 genéricos y rclone las reintentaba
	// una y otra vez, alargando el bloqueo. Las lecturas se sirven de la caché local.
	if s.rejectWriteDuringWAFBlock(lw, method, urlPath) {
		return
	}

	// 1c. Modo web sin sesión: las escrituras fallarían todas con 401. Va después de la
	// autenticación, para no decir a cualquiera si la sesión está caída ni saltarse el
	// WWW-Authenticate, y de las sondas de Duplicati, que no llegan a la nube.
	if s.rechazarSinSesion(lw, method, urlPath) {
		return
	}

	// 2. Rechazar PUT a colecciones según RFC 4918 §9.7.1 y validar límite de subida
	if method == "PUT" {
		if strings.HasSuffix(urlPath, "/") {
			http.Error(lw, "Cannot PUT to a collection", http.StatusMethodNotAllowed)
			return
		}
		// Con la base SQLite sincronizada se comprueba en local (sin consultar a la API).
		if folder, _, isFolder, err := s.fs.resolvePathOpts(urlPath, !s.fs.localMetadataReady()); err == nil && isFolder && folder != nil {
			logger.Log("[WebDAV] ℹ️ Rechazado PUT sobre carpeta existente: '%s' (RFC 4918 405 Method Not Allowed)", urlPath)
			http.Error(lw, "Cannot PUT to a collection", http.StatusMethodNotAllowed)
			return
		}
		maxBytes := GetMaxUploadBytes()
		if maxBytes > 0 && r.ContentLength > maxBytes {
			logger.Log("[WebDAV] ❌ Subida rechazada por superar límite (%d bytes > %d bytes): '%s'", r.ContentLength, maxBytes, urlPath)
			http.Error(lw, "Request Entity Too Large", http.StatusRequestEntityTooLarge)
			return
		}

		// Vigilar que el cuerpo llegue entero (ver uploadGuard en fs.go).
		guard := &uploadGuard{expected: r.ContentLength}
		// Subidas masivas (p. ej. un script de migración con rclone --header-upload
		// "X-Upload-Priority: bulk"): ceden los huecos a las demás.
		guard.bulk = strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Upload-Priority")), "bulk")
		if r.Body != nil {
			r.Body = &guardedBody{rc: r.Body, guard: guard}
		}
		r = r.WithContext(context.WithValue(r.Context(), uploadGuardKey{}, guard))

		var exceededFlag atomic.Bool
		if maxBytes > 0 && r.Body != nil {
			r.Body = &maxUploadReader{rc: r.Body, remaining: maxBytes, path: urlPath, exceededFlag: &exceededFlag}
		}
		s.activeWG.Add(1)
		defer s.activeWG.Done()

		// Conservar la fecha de modificación original si el cliente envía X-OC-Mtime
		r = withOCMtime(lw, r)

		pw := &putStatusInterceptor{ResponseWriter: lw, exceededFlag: &exceededFlag, guard: guard}
		s.handler.ServeHTTP(pw, r)
		if r.Context().Err() != nil && s.lockSys != nil {
			s.lockSys.unlockPath(time.Now(), urlPath)
		}
		return
	}

	// 3. Manejo de DELETE: auto-liberar bloqueos huérfanos cuando se recibe un DELETE
	// incondicional (sin cabecera If o sin el token del bloqueo) sobre un recurso bloqueado.
	// Clientes como Windows WebClient envían un DELETE incondicional tras cancelaciones o
	// timeouts dejando el bloqueo colgado.
	if method == "DELETE" {
		if s.lockSys != nil && !s.lockSys.hasTokenInIf(urlPath, r.Header.Get("If")) {
			if s.lockSys.unlockPath(time.Now(), urlPath) {
				logger.Log("[WebDAV] 🔓 Liberado bloqueo huérfano antes de DELETE sobre '%s'", urlPath)
			}
		}
		buf := &bufferedResponse{header: make(http.Header)}
		s.handler.ServeHTTP(buf, r)
		if buf.code == 0 {
			buf.code = http.StatusOK
		}
		if buf.code == http.StatusMethodNotAllowed && s.fs != nil &&
			errors.Is(s.fs.LastRemoveErr(), sapi.ErrSessionRefreshTransient) {
			lw.Header().Del("Content-Length")
			lw.Header().Set("Retry-After", "30")
			http.Error(lw, "SAPI session refresh temporarily unavailable; retry later", http.StatusServiceUnavailable)
		} else {
			for k, vv := range buf.header {
				for _, v := range vv {
					lw.Header().Add(k, v)
				}
			}
			lw.WriteHeader(buf.code)
			if buf.body.Len() > 0 {
				_, _ = lw.Write(buf.body.Bytes())
			}
		}
		// RFC 4918 §7.4: eliminar un recurso debe eliminar todos sus bloqueos
		if s.lockSys != nil {
			s.lockSys.unlockPath(time.Now(), urlPath)
		}
		return
	}

	// COPY de un archivo: copia en la nube, como la web, sin descargar ni subir.
	if method == "COPY" && s.tryServerCopy(lw, r) {
		return
	}

	// MOVE que solo cambia mayúsculas ("Informe.txt" -> "informe.txt").
	if method == "MOVE" && s.tryCaseOnlyRename(lw, r) {
		return
	}

	// MOVE: si O2 no pudo completarlo por algo pasajero, 503 + Retry-After con el motivo
	// en vez del 403 de x/net/webdav (ver moveGuard en fs.go).
	if method == "MOVE" {
		g := &moveGuard{}
		mw := &moveStatusInterceptor{ResponseWriter: lw, guard: g}
		s.handler.ServeHTTP(mw, r.WithContext(context.WithValue(r.Context(), moveGuardKey{}, g)))
		return
	}

	// 4. Prevenir doble descarga en GET y sniffing en HEAD pre-configurando Content-Type
	if method == "GET" || method == "HEAD" {
		if s.serveGalleryBrowserHTML(lw, r, urlPath) {
			return
		}
		ext := filepath.Ext(urlPath)
		ct := mime.TypeByExtension(ext)
		if ct == "" {
			ct = "application/octet-stream"
		}
		lw.Header().Set("Content-Type", ct)

		// Vigilar que el cuerpo llegue entero: si O2 responde 200/206 con la longitud
		// anunciada pero no entrega ni un byte (p. ej. un archivo recién subido que aún
		// no se sirve), convertir ese cuerpo vacío en un 5xx completo en vez de un
		// 200/206 truncado que el cliente tomaría por bueno. Un cuerpo corto (truncado
		// a mitad de la transmisión) se deja como está: el cliente ya lo detecta con
		// 'unexpected EOF', igual que hasta ahora.
		var out http.ResponseWriter = lw
		var tw *transferWriter
		if method == "GET" {
			tw = &transferWriter{ResponseWriter: lw, path: urlPath}
			out = tw
		}
		g := &getBodyGuard{ResponseWriter: out, isHEAD: method == "HEAD"}
		s.handler.ServeHTTP(g, r)
		g.finish()
		if tw != nil {
			tw.done()
		}
		return
	}

	// 5. Interceptar PROPFIND para inyectar cuotas RFC 4331 si las solicitan (Hyper Backup / Duplicati)
	if isPropfind {
		if s.fs != nil {
			s.fs.MaybeTriggerSync()
		}
		r = r.WithContext(withPropfindCache(r.Context()))
		rw := &responseInterceptor{
			ResponseWriter: lw,
			body:           bytes.NewBuffer(nil),
			fs:             s.fs,
		}
		s.handler.ServeHTTP(rw, r)
		rw.flush()
		return
	}

	s.handler.ServeHTTP(lw, r)
}

// getBodyGuard envuelve el ResponseWriter de un GET/HEAD y retrasa el envío de la
// cabecera hasta el primer byte del cuerpo. Así, si el handler anuncia 200/206 con
// longitud > 0 pero acaba sin escribir ni un byte (O2 devuelve el contenido vacío de
// un archivo que aún no sirve), se sustituye por un 5xx completo en vez de entregar un
// 200/206 truncado que el cliente tomaría por bueno. Un cuerpo corto (algún byte y
// luego EOF) no se toca: ya se detecta como 'unexpected EOF'. HEAD y las respuestas de
// longitud 0 legítimas (archivo vacío) tampoco se alteran.
type getBodyGuard struct {
	http.ResponseWriter
	isHEAD       bool
	code         int
	wroteHeader  bool
	flushed      bool
	bytesWritten int64
}

func (g *getBodyGuard) WriteHeader(code int) {
	if g.flushed {
		return
	}
	g.code = code
	g.wroteHeader = true
}

func (g *getBodyGuard) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if !g.flushed {
		g.flushReal()
	}
	n, err := g.ResponseWriter.Write(p)
	g.bytesWritten += int64(n)
	return n, err
}

// flushReal envía al cliente la cabecera capturada tal cual.
func (g *getBodyGuard) flushReal() {
	if g.flushed {
		return
	}
	g.flushed = true
	code := g.code
	if !g.wroteHeader {
		code = http.StatusOK
	}
	g.ResponseWriter.WriteHeader(code)
}

// finish se llama tras volver el handler. Si la cabecera aún no se envió y resulta ser
// un 200/206 con longitud anunciada > 0 del que no salió ni un byte, se convierte en
// 503 completo; en cualquier otro caso se envía la cabecera capturada sin cambios.
func (g *getBodyGuard) finish() {
	if g.flushed || !g.wroteHeader {
		return
	}
	if !g.isHEAD && (g.code == http.StatusOK || g.code == http.StatusPartialContent) {
		expected, _ := strconv.ParseInt(g.Header().Get("Content-Length"), 10, 64)
		if expected > 0 && g.bytesWritten == 0 {
			const msg = "upstream devolvió un cuerpo vacío para un archivo no vacío"
			g.flushed = true
			h := g.Header()
			h.Del("Content-Range")
			h.Del("Etag")
			h.Del("Last-Modified")
			h.Set("Content-Length", strconv.Itoa(len(msg)))
			g.ResponseWriter.WriteHeader(http.StatusServiceUnavailable)
			_, _ = g.ResponseWriter.Write([]byte(msg))
			return
		}
	}
	g.flushReal()
}

type maxUploadReader struct {
	rc           io.ReadCloser
	remaining    int64
	exceeded     bool
	path         string
	exceededFlag *atomic.Bool
}

func (m *maxUploadReader) Read(p []byte) (int, error) {
	if m.exceeded {
		return 0, ErrUploadTooLarge
	}
	n, err := m.rc.Read(p)
	if int64(n) > m.remaining {
		m.exceeded = true
		if m.exceededFlag != nil {
			m.exceededFlag.Store(true)
		}
		return n, nil
	}
	m.remaining -= int64(n)
	return n, err
}

func (m *maxUploadReader) Close() error {
	return m.rc.Close()
}

// putStatusInterceptor convierte el error de tamaño excedido durante streaming PUT en HTTP 413.
type putStatusInterceptor struct {
	http.ResponseWriter
	exceededFlag *atomic.Bool
	guard        *uploadGuard
	wroteHeader  bool
	retryBody    bool // se respondió 503: el cuerpo es el motivo, no el texto del 405
	ownBody      bool // se respondió 503 o 415: el cuerpo es el del proxy, no el del 405
}

func (p *putStatusInterceptor) WriteHeader(statusCode int) {
	unsupportedMsg := ""
	if ((p.exceededFlag != nil && p.exceededFlag.Load()) || (p.guard != nil && p.guard.tooLarge.Load())) && statusCode >= 400 {
		statusCode = http.StatusRequestEntityTooLarge
	} else if p.guard != nil && p.guard.unsupported.Load() && statusCode >= 400 {
		// MED-1050: definitivo. Sin Retry-After; 415 no lo reintentan los clientes.
		h := p.ResponseWriter.Header()
		h.Del("Content-Length")
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("X-Content-Type-Options", "nosniff")
		statusCode = http.StatusUnsupportedMediaType
		unsupportedMsg = "O2 Cloud no admite este archivo: su contenido no corresponde a la extensión (MED-1050). Reintentarlo no lo arreglará.\n"
	} else if p.guard != nil && p.guard.streamFailed.Load() && statusCode >= 400 {
		// Subida en flujo sin copia local fallida: 503 para que el cliente (rclone)
		// la trate como transitoria y la repita, en vez del 405 genérico.
		p.Header().Set("Retry-After", "5")
		statusCode = http.StatusServiceUnavailable
	} else if p.guard != nil && p.guard.retryLater.Load() && statusCode == http.StatusMethodNotAllowed {
		h := p.ResponseWriter.Header()
		h.Set("Retry-After", "30")
		h.Del("Content-Length")
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("X-Content-Type-Options", "nosniff")
		statusCode = http.StatusServiceUnavailable
		p.retryBody = true
	}
	p.wroteHeader = true
	p.ownBody = p.retryBody || unsupportedMsg != ""
	p.ResponseWriter.WriteHeader(statusCode)
	if unsupportedMsg != "" {
		_, _ = p.ResponseWriter.Write([]byte(unsupportedMsg))
	}
	if p.retryBody {
		msg := "O2 Cloud no aceptó la subida; reinténtalo en 30 s"
		if r, ok := p.guard.reason.Load().(string); ok && r != "" {
			msg += ": " + r
		}
		_, _ = p.ResponseWriter.Write([]byte(msg + "\n"))
	}
}

// Write descarta el cuerpo del 405 original («Method Not Allowed») cuando se ha
// respondido 503: ya se escribió el motivo.
func (p *putStatusInterceptor) Write(b []byte) (int, error) {
	if p.ownBody {
		return len(b), nil
	}
	return p.ResponseWriter.Write(b)
}

// WithAccountQuota envuelve la respuesta de un PROPFIND servido por otro (la
// pasarela del WebDAV público) para que lleve la cuota real de la cuenta, como las
// del WebDAV en bruto. Llamar a la función devuelta al terminar.
func (s *Server) WithAccountQuota(w http.ResponseWriter) (http.ResponseWriter, func()) {
	if s == nil || s.fs == nil {
		return w, func() {}
	}
	rw := &responseInterceptor{ResponseWriter: w, body: &bytes.Buffer{}, fs: s.fs}
	return rw, rw.flush
}

type responseInterceptor struct {
	http.ResponseWriter
	body        *bytes.Buffer
	statusCode  int
	wroteHeader bool
	fs          *MovistarFS
}

func (r *responseInterceptor) WriteHeader(statusCode int) {
	r.statusCode = statusCode
	r.wroteHeader = true
}

func (r *responseInterceptor) Write(b []byte) (int, error) {
	return r.body.Write(b)
}

func (r *responseInterceptor) flush() {
	if r.statusCode == 0 {
		r.statusCode = http.StatusOK
	}

	rawXML := r.body.String()

	// Si es una respuesta multistatus de WebDAV, inyectamos o corregimos cuotas RFC 4331
	if strings.Contains(rawXML, "<D:multistatus") || strings.Contains(rawXML, "<d:multistatus") {
		space := r.fs.GetStorageSpace()
		usedBytes := space.UsedBytes
		// Cuentas ilimitadas: siempre 10 TiB libres virtuales (no se resta lo usado,
		// que puede superar esa cifra).
		var availBytes int64 = 10 * 1024 * 1024 * 1024 * 1024
		if !space.NoLimit && space.FreeBytes > 0 {
			availBytes = space.FreeBytes
		}

		prefix := "D"
		re200 := re200Upper
		reResp := reRespUpper
		if strings.Contains(rawXML, "<d:") {
			prefix = "d"
			re200 = re200Lower
			reResp = reRespLower
		}

		quotaXML := fmt.Sprintf("<%[1]s:quota-available-bytes>%[2]d</%[1]s:quota-available-bytes><%[1]s:quota-used-bytes>%[3]d</%[1]s:quota-used-bytes>", prefix, availBytes, usedBytes)

		// Limpiar e inyectar quotaXML SOLO en el primer <response> (el recurso solicitado).
		// En restXML solo limpiamos si realmente contiene tags "quota-" (p. ej. PROPFIND con
		// prop explícita de cuota), evitando copiar/escanear decenas de MB en allprop.
		if locResp := reResp.FindStringIndex(rawXML); locResp != nil {
			firstResp := rawXML[:locResp[1]]
			restXML := rawXML[locResp[1]:]

			firstResp = anyQuotaRegex.ReplaceAllString(firstResp, "")
			firstResp = emptyQuotaRegex.ReplaceAllString(firstResp, "")
			firstResp = empty404Regex.ReplaceAllString(firstResp, "")

			if strings.Contains(restXML, "quota-") || strings.Contains(restXML, "QUOTA-") {
				restXML = anyQuotaRegex.ReplaceAllString(restXML, "")
				restXML = emptyQuotaRegex.ReplaceAllString(restXML, "")
				restXML = empty404Regex.ReplaceAllString(restXML, "")
			}

			if loc200 := re200.FindStringIndex(firstResp); loc200 != nil {
				firstResp = firstResp[:loc200[0]] + quotaXML + "</" + prefix + ":prop><" + prefix + ":status>HTTP/1.1 200 OK</" + prefix + ":status>" + firstResp[loc200[1]:]
			} else if idxProp := strings.Index(firstResp, "</"+prefix+":prop>"); idxProp != -1 {
				firstResp = firstResp[:idxProp] + quotaXML + firstResp[idxProp:]
			} else if locEnd := reResp.FindStringIndex(firstResp); locEnd != nil {
				newPropstat := fmt.Sprintf("<%[1]s:propstat><%[1]s:prop>%[2]s</%[1]s:prop><%[1]s:status>HTTP/1.1 200 OK</%[1]s:status></%[1]s:propstat>", prefix, quotaXML)
				firstResp = firstResp[:locEnd[0]] + newPropstat + firstResp[locEnd[0]:]
			}

			for k, v := range r.Header() {
				r.ResponseWriter.Header()[k] = v
			}
			r.ResponseWriter.Header().Set("Content-Length", fmt.Sprintf("%d", len(firstResp)+len(restXML)))
			r.ResponseWriter.WriteHeader(r.statusCode)
			_, _ = io.WriteString(r.ResponseWriter, firstResp)
			_, _ = io.WriteString(r.ResponseWriter, restXML)
			return
		}
	}

	for k, v := range r.Header() {
		r.ResponseWriter.Header()[k] = v
	}
	r.ResponseWriter.Header().Set("Content-Length", fmt.Sprintf("%d", len(rawXML)))
	r.ResponseWriter.WriteHeader(r.statusCode)
	_, _ = io.WriteString(r.ResponseWriter, rawXML)
}

// resilientLockSystem envuelve webdav.LockSystem para liberar automáticamente bloqueos
// huérfanos cuando un cliente (como Windows WebClient tras un timeout o cancelación)
// envía un DELETE o PUT sin cabecera If sobre un recurso cuyo bloqueo quedó colgado.
type resilientLockSystem struct {
	inner  webdav.LockSystem
	mu     sync.Mutex
	byPath map[string]map[string]struct{}
	byTok  map[string]string
}

func newResilientLockSystem() *resilientLockSystem {
	return &resilientLockSystem{
		inner:  webdav.NewMemLS(),
		byPath: make(map[string]map[string]struct{}),
		byTok:  make(map[string]string),
	}
}

func cleanLockPath(p string) string {
	return path.Clean("/" + strings.TrimSpace(p))
}

// implicitLockWait es cuánto espera el bloqueo implícito de una petición (el que
// x/net/webdav pone mientras dura un MKCOL, PUT, MOVE...) a que se libere otro
// sobre la misma ruta, antes de responder 423.
var implicitLockWait = 10 * time.Second

func (l *resilientLockSystem) Create(now time.Time, details webdav.LockDetails) (string, error) {
	tok, err := l.inner.Create(now, details)
	// Dos peticiones simultáneas sobre la misma ruta (p. ej. dos subidas que crean a
	// la vez la carpeta de una temporada nueva) chocan con el bloqueo implícito de la
	// otra: la segunda espera a que acabe la primera en vez de fallar con 423. Los
	// bloqueos explícitos de un cliente (LOCK, con propietario y caducidad) no esperan.
	implicit := details.OwnerXML == "" && details.Duration < 0
	for deadline := time.Now().Add(implicitLockWait); implicit && errors.Is(err, webdav.ErrLocked) && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		tok, err = l.inner.Create(time.Now(), details)
	}
	if err != nil {
		return "", err
	}
	cp := cleanLockPath(details.Root)
	l.mu.Lock()
	if l.byPath[cp] == nil {
		l.byPath[cp] = make(map[string]struct{})
	}
	l.byPath[cp][tok] = struct{}{}
	l.byTok[tok] = cp
	l.mu.Unlock()
	return tok, nil
}

func (l *resilientLockSystem) Refresh(now time.Time, token string, duration time.Duration) (webdav.LockDetails, error) {
	return l.inner.Refresh(now, token, duration)
}

func (l *resilientLockSystem) Unlock(now time.Time, token string) error {
	l.mu.Lock()
	if cp, ok := l.byTok[token]; ok {
		delete(l.byTok, token)
		if set := l.byPath[cp]; set != nil {
			delete(set, token)
			if len(set) == 0 {
				delete(l.byPath, cp)
			}
		}
	}
	l.mu.Unlock()
	return l.inner.Unlock(now, token)
}

func (l *resilientLockSystem) hasTokenInIf(p, ifHdr string) bool {
	if ifHdr == "" {
		return false
	}
	cp := cleanLockPath(p)
	l.mu.Lock()
	defer l.mu.Unlock()

	for curr := cp; curr != "" && curr != "." && curr != "/"; curr = path.Dir(curr) {
		for tok := range l.byPath[curr] {
			if strings.Contains(ifHdr, tok) {
				return true
			}
		}
	}
	for tok := range l.byPath["/"] {
		if strings.Contains(ifHdr, tok) {
			return true
		}
	}
	return false
}

func (l *resilientLockSystem) unlockPath(now time.Time, p string) bool {
	if p == "" {
		return false
	}
	cp := cleanLockPath(p)
	prefix := cp
	if prefix != "/" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	l.mu.Lock()
	var pathsToClean []string
	var tokens []string
	for k, set := range l.byPath {
		if k == cp || (prefix != "/" && strings.HasPrefix(k, prefix)) {
			pathsToClean = append(pathsToClean, k)
			for tok := range set {
				tokens = append(tokens, tok)
				delete(l.byTok, tok)
			}
		}
	}
	for _, k := range pathsToClean {
		delete(l.byPath, k)
	}
	l.mu.Unlock()

	unlocked := false
	for _, tok := range tokens {
		if err := l.inner.Unlock(now, tok); err == nil {
			unlocked = true
		}
	}
	return unlocked
}

func (l *resilientLockSystem) Confirm(now time.Time, name0, name1 string, conditions ...webdav.Condition) (func(), error) {
	release, err := l.inner.Confirm(now, name0, name1, conditions...)
	if errors.Is(err, webdav.ErrLocked) && len(conditions) == 0 {
		u0 := l.unlockPath(now, name0)
		u1 := l.unlockPath(now, name1)
		if u0 || u1 {
			logger.Log("[WebDAV] 🔓 Liberado bloqueo huérfano sobre '%s'", name0)
			return l.inner.Confirm(now, name0, name1, conditions...)
		}
	}
	return release, err
}

// isExpectedNotFound indica un "no existe" que es lo normal, no un error:
//   - en una consulta: los clientes (rclone, Duplicati...) comprueban si un archivo
//     existe antes de subirlo;
//   - en un MKCOL, cuando falta la carpeta padre (409): rclone crea primero la carpeta
//     más profunda y, si responde 409, crea la de arriba y repite;
//   - en un DELETE: borrar algo que ya no está deja el mismo resultado, y es lo que
//     hace rclone tras una subida rechazada (el proxy ya retiró lo creado).
//
// En MOVE sí se registra.
func isExpectedNotFound(method string, err error) bool {
	if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	switch method {
	case "PROPFIND", "HEAD", "GET", "DELETE":
		return true
	case "MKCOL":
		// MKCOL sin carpeta madre responde 409 y el cliente (p. ej. rclone) crea
		// entonces la madre y lo repite: es parte del protocolo, no un error.
		return true
	}
	return false
}

// rejectWriteDuringWAFBlock responde 503 + Retry-After a las escrituras que necesitan un
// servidor de O2 que está en pausa por un bloqueo del WAF. Devuelve true si ha respondido.
//   - PUT: solo necesita el servidor de subidas (la consulta "¿existe ya?" a la API se
//     salta sola si la API está en pausa). Se rechaza solo si están en pausa las subidas.
//   - MKCOL: si la carpeta ya existe se resuelve en local (rclone hace un MKCOL antes de
//     cada subida); solo crear una carpeta nueva necesita la API.
//   - DELETE, MOVE, COPY: necesitan la API.
func (s *Server) rejectWriteDuringWAFBlock(w http.ResponseWriter, method, urlPath string) bool {
	if s.fs == nil || s.fs.client == nil {
		return false
	}
	var until time.Time
	switch method {
	case "PUT":
		until = s.fs.client.WAFUploadBlockedUntil()
	case "MKCOL":
		until = s.fs.client.WAFBlockedUntil()
		if !until.IsZero() {
			if _, _, isFolder, err := s.fs.resolvePath(urlPath); err == nil && isFolder {
				return false
			}
		}
	case "DELETE", "MOVE", "COPY":
		until = s.fs.client.WAFBlockedUntil()
	default:
		return false
	}
	if until.IsZero() {
		return false
	}
	secs := int(time.Until(until).Seconds()) + 1
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	http.Error(w, fmt.Sprintf("O2 Cloud firewall (WAF) block: %s paused until %s", strings.ToLower(method), until.Local().Format("15:04")), http.StatusServiceUnavailable)
	return true
}

func (s *Server) guardGalleryRequest(w http.ResponseWriter, r *http.Request, method, urlPath string) bool {
	if s == nil || s.fs == nil {
		return false
	}
	cleanPath := path.Clean("/" + urlPath)
	var dstPath string
	if method == "MOVE" || method == "COPY" {
		if u, err := url.Parse(r.Header.Get("Destination")); err == nil && u.Path != "" {
			dstPath = path.Clean("/" + u.Path)
		}
	}

	switch method {
	case "MKCOL":
		if s.fs.isGalleryPath(cleanPath) {
			http.Error(w, "Forbidden: cannot create folders in virtual gallery", http.StatusForbidden)
			return true
		}
	case "MOVE":
		if s.fs.isGalleryPath(cleanPath) || (dstPath != "" && s.fs.isGalleryPath(dstPath)) {
			http.Error(w, "Forbidden: cannot move items into or out of virtual gallery", http.StatusForbidden)
			return true
		}
	case "COPY":
		if dstPath != "" && s.fs.isGalleryPath(dstPath) {
			http.Error(w, "Forbidden: cannot copy items into virtual gallery", http.StatusForbidden)
			return true
		}
	case "DELETE":
		if s.fs.isGalleryPath(cleanPath) {
			if !config.GalleryDelete() {
				http.Error(w, "Forbidden: gallery delete is disabled (GALLERY_DELETE=false)", http.StatusForbidden)
				return true
			}
			if s.fs.isGalleryVirtualDir(cleanPath) {
				http.Error(w, "Forbidden: cannot delete virtual gallery directory", http.StatusForbidden)
				return true
			}
		}
	case "PUT":
		if s.fs.isGalleryPath(cleanPath) {
			if !config.GalleryUpload() {
				http.Error(w, "Forbidden: gallery upload is disabled (GALLERY_UPLOAD=false)", http.StatusForbidden)
				return true
			}
			if strings.HasSuffix(urlPath, "/") || s.fs.isGalleryVirtualDir(cleanPath) {
				http.Error(w, "Cannot PUT to a collection", http.StatusMethodNotAllowed)
				return true
			}
			if !s.fs.validGalleryUploadPath(cleanPath) {
				http.Error(w, "Not Found: invalid virtual gallery path", http.StatusNotFound)
				return true
			}
			if !sapi.IsGalleryMediaName(path.Base(cleanPath)) {
				http.Error(w, "Unsupported Media Type: virtual gallery only accepts photos and videos", http.StatusUnsupportedMediaType)
				return true
			}
			if r.ContentLength == 0 {
				http.Error(w, "Unsupported Media Type: virtual gallery does not accept empty files", http.StatusUnsupportedMediaType)
				return true
			}
		}
	}
	return false
}

// moveStatusInterceptor convierte en 503 + Retry-After el 403 de un MOVE que falló por
// algo pasajero de O2 (moveGuard), con el motivo en el cuerpo.
type moveStatusInterceptor struct {
	http.ResponseWriter
	guard   *moveGuard
	ownBody bool
}

func (m *moveStatusInterceptor) WriteHeader(statusCode int) {
	if m.guard != nil && m.guard.retryLater.Load() && statusCode == http.StatusForbidden {
		h := m.ResponseWriter.Header()
		h.Set("Retry-After", "30")
		h.Del("Content-Length")
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("X-Content-Type-Options", "nosniff")
		m.ownBody = true
		m.ResponseWriter.WriteHeader(http.StatusServiceUnavailable)
		reason, _ := m.guard.reason.Load().(string)
		_, _ = m.ResponseWriter.Write([]byte(reason + "\n"))
		return
	}
	m.ResponseWriter.WriteHeader(statusCode)
}

func (m *moveStatusInterceptor) Write(b []byte) (int, error) {
	if m.ownBody {
		return len(b), nil // el cuerpo es el motivo; se descarta el «Forbidden» de x/net/webdav
	}
	return m.ResponseWriter.Write(b)
}

// drainSmallAuthBody consume cuerpos XML pequeños (p. ej. PROPFIND en NTLM) antes de
// responder 401 para mantener viva la conexión TCP, pero evita leer el cuerpo en PUT,
// peticiones con Expect: 100-continue o cuerpos grandes/chunked; leer r.Body en esos casos
// hace que net/http emita "100 Continue" prematuro antes del 401 y rompa clientes como
// Synology File Station (libcurl), que abortan sin reintentar con Authorization.
func drainSmallAuthBody(r *http.Request) {
	if r == nil || r.Body == nil {
		return
	}
	if r.Method == http.MethodPut {
		return
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Expect")), "100-continue") {
		return
	}
	if r.ContentLength <= 0 || r.ContentLength > 64*1024 {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 64*1024))
}
