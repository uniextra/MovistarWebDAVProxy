package config

import "testing"

// En modo web nunca se habla como la app, ni forzando el perfil desktop.
func TestOfficialClientNoEnModoWeb(t *testing.T) {
	t.Setenv("SAPI_CLIENT_PROFILE", "desktop")
	t.Setenv("SAPI_OFFICIAL_CLIENT", "true")
	t.Setenv("WEB_SESSION", "")
	if !OfficialClient() {
		t.Fatal("con el perfil desktop debe hablar como la app")
	}
	t.Setenv("WEB_SESSION", "true")
	if OfficialClient() {
		t.Fatal("en modo web no debe hablar como la app")
	}
}
