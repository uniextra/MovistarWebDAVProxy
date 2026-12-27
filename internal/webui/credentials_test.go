package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"movistar-webdav-proxy/internal/config"
)

func TestWebDAVCredentials(t *testing.T) {
	t.Setenv("WEBDAV_USER", "dav")
	t.Setenv("WEBDAV_PASSWORD", "clave-dav")
	t.Setenv("WEBDAV_PASSWORD_HASH", "")
	pedir := func(h http.Handler, body string, login bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/webdav_credentials", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if login {
			req.SetBasicAuth("admin", "secreta")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	h, _ := setupTestWebUI(t, config.AuthConfig{Username: "admin", Password: "secreta"})
	if rec := pedir(h, `{"reveal":true}`, false); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "clave-dav") {
		t.Errorf("sin entrar en el panel: %d %s", rec.Code, rec.Body)
	}
	if rec := pedir(h, `{"reveal":false}`, true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dav"`) || strings.Contains(rec.Body.String(), "clave-dav") {
		t.Errorf("sin reveal: %d %s", rec.Code, rec.Body)
	}
	if rec := pedir(h, `{"reveal":true}`, true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "clave-dav") || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Errorf("con reveal: %d %s", rec.Code, rec.Body)
	}
	abierto, _ := setupTestWebUI(t, config.AuthConfig{AuthDisabled: true})
	if rec := pedir(abierto, `{"reveal":true}`, false); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "clave-dav") {
		t.Errorf("panel abierto: %d %s", rec.Code, rec.Body)
	}
}

// Todo lo que llaman los onclick del panel debe existir (copyDav no existía).
func TestPanelHandlersExist(t *testing.T) {
	b, err := os.ReadFile("templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, m := range regexp.MustCompile(`\bon[a-z]+="(?:if \([^"]*\) )?([A-Za-z_]\w*)\(`).FindAllStringSubmatch(html, -1) {
		if !strings.Contains(html, "function "+m[1]+"(") {
			t.Errorf("el panel llama a %s() y no está definida", m[1])
		}
	}
}
