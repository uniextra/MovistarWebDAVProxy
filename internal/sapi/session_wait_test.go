package sapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"movistar-webdav-proxy/internal/config"
)

// kickSession simula webclient.Session: al recibir Kick descubre que la sesión
// está caída y la «renueva» al poco; mientras, Movistar responde 403.
type kickSession struct {
	logged  atomic.Bool
	kicks   atomic.Int32
	expired *atomic.Bool // compartido con el servidor: 403 mientras sea true
	renewIn time.Duration
}

func (s *kickSession) CheckLogin(context.Context) bool { return s.logged.Load() }
func (s *kickSession) LoggedIn() bool                  { return s.logged.Load() }
func (s *kickSession) Kick() {
	if s.kicks.Add(1) > 1 {
		return
	}
	s.logged.Store(false)
	go func() {
		time.Sleep(s.renewIn)
		s.expired.Store(false)
		s.logged.Store(true)
	}()
}

func sessionWaitServer(t *testing.T, expired *atomic.Bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dl/a":
			if expired.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = io.WriteString(w, webTestContent)
		case "/sapi/media":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"media":[{"id":"7","name":"a.bin","url":"http://`+r.Host+`/dl/a"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func withFastPoll(t *testing.T) {
	t.Helper()
	old := sessionPoll
	sessionPoll = 10 * time.Millisecond
	t.Cleanup(func() { sessionPoll = old })
}

// Con la sesión invalidada en el servidor, la descarga ya no devuelve el error al
// momento (lo que llegaba al cliente como 503): espera a la renovación y la completa.
func TestDownload403_WaitsForSessionRenewal(t *testing.T) {
	withFastPoll(t)
	var expired atomic.Bool
	expired.Store(true)
	srv := sessionWaitServer(t, &expired)

	ws := &kickSession{expired: &expired, renewIn: 80 * time.Millisecond}
	ws.logged.Store(true)
	c, err := NewClient(config.AccountConfig{Provider: "movistar"})
	if err != nil {
		t.Fatal(err)
	}
	c.SetBaseURLs(srv.URL+"/sapi", srv.URL)
	c.EnableWebSession(ws, http.DefaultTransport)

	rc, err := c.DownloadFileStreamRange(MediaItem{ID: "7", Name: "a.bin", Size: int64(len(webTestContent))}, 0)
	if err != nil {
		t.Fatalf("la descarga debía recuperarse tras renovar la sesión: %v", err)
	}
	if got := readAll(t, rc); got != webTestContent {
		t.Fatalf("contenido %q", got)
	}
	if ws.kicks.Load() == 0 {
		t.Error("el 403 debía avisar a la sesión (Kick)")
	}
}

// Si la sesión sigue válida, el 403 es de otra cosa: no se espera el minuto y
// medio, se devuelve el error enseguida.
func TestDownload403_SessionOKDoesNotWait(t *testing.T) {
	withFastPoll(t)
	var expired atomic.Bool
	expired.Store(true) // 403 siempre
	srv := sessionWaitServer(t, &expired)

	ws := &okKickSession{}
	c, err := NewClient(config.AccountConfig{Provider: "movistar"})
	if err != nil {
		t.Fatal(err)
	}
	c.SetBaseURLs(srv.URL+"/sapi", srv.URL)
	c.EnableWebSession(ws, http.DefaultTransport)

	start := time.Now()
	_, err = c.DownloadFileStreamRange(MediaItem{ID: "7", Name: "a.bin", Size: int64(len(webTestContent))}, 0)
	if err == nil {
		t.Fatal("con 403 permanente debía fallar")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("con sesión válida no debía esperar (%v)", d)
	}
}

type okKickSession struct{}

func (okKickSession) CheckLogin(context.Context) bool { return true }
func (okKickSession) LoggedIn() bool                  { return true }
func (okKickSession) Kick()                           {}

func TestDownloadSessionWait(t *testing.T) {
	t.Setenv("DOWNLOAD_SESSION_WAIT", "")
	if d := downloadSessionWait(); d != 90*time.Second {
		t.Errorf("por defecto %v", d)
	}
	t.Setenv("DOWNLOAD_SESSION_WAIT", "0")
	if d := downloadSessionWait(); d != 0 {
		t.Errorf("0 lo desactiva, salió %v", d)
	}
	t.Setenv("DOWNLOAD_SESSION_WAIT", "30s")
	if d := downloadSessionWait(); d != 30*time.Second {
		t.Errorf("%v", d)
	}
}
