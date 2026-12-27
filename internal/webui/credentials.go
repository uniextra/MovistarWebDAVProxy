package webui

import (
	"net/http"

	"movistar-webdav-proxy/internal/config"
)

// handleWebDAVCredentials da al panel el usuario WebDAV y, solo con reveal, la
// contraseña. Nunca la entrega si el panel está abierto sin autenticación.
func (s *Server) handleWebDAVCredentials(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reveal bool `json:"reveal"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := config.LoadWebDAVAuthConfig()
	out := map[string]interface{}{"status": "ok", "username": cfg.Username}
	if req.Reveal {
		fail := func(code int, msg string) {
			jsonResponse(w, code, map[string]interface{}{"status": "error", "message": msg})
		}
		switch {
		case s.authCfg.AuthDisabled || s.authCfg.Username == "" || (s.authCfg.Password == "" && s.authCfg.PasswordHash == ""):
			fail(http.StatusForbidden, "El panel no pide contraseña: por seguridad no se muestra la de WebDAV")
			return
		case cfg.Password == "" && cfg.PasswordHash != "":
			fail(http.StatusConflict, "Solo está guardado el hash de la contraseña (WEBDAV_PASSWORD_HASH)")
			return
		case cfg.Password == "":
			fail(http.StatusConflict, "No hay contraseña WebDAV configurada")
			return
		}
		out["password"] = cfg.Password
	}
	jsonResponse(w, http.StatusOK, out)
}
