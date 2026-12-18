package webdav

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"movistar-webdav-proxy/internal/cache"
	"movistar-webdav-proxy/internal/config"
	"movistar-webdav-proxy/internal/sapi"
)

// Un archivo de 0 bytes se sube siempre a la nube como cualquier otro: no queda
// emulado en SQLite y se lee vacío.
func TestRealEmptyFiles_PutUploadsToCloud(t *testing.T) {
	srv, ms, _, cleanup := setupTestWebDAVServerWithDB(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("PUT", "/Backups/vacio.cinfo", bytes.NewReader(nil)))
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
		t.Fatalf("PUT de 0 bytes: %d %s", rec.Code, rec.Body.String())
	}
	if vf, _ := ms.GetVirtualEmptyFile(200, "vacio.cinfo"); vf != nil {
		t.Fatal("no debe quedar emulado en SQLite")
	}
	m, err := ms.GetMediaByFolderAndName(200, "vacio.cinfo")
	if err != nil || m == nil || m.Size != 0 {
		t.Fatalf("debe estar en la nube como archivo de 0 bytes: %+v, %v", m, err)
	}

	get := httptest.NewRecorder()
	srv.ServeHTTP(get, httptest.NewRequest("GET", "/Backups/vacio.cinfo", nil))
	if body, _ := io.ReadAll(get.Body); get.Code != http.StatusOK || len(body) != 0 {
		t.Fatalf("GET: %d, %d bytes", get.Code, len(body))
	}
}

// Los vacíos de bloqueo de Hyper Backup viven segundos: siguen emulados.
func TestRealEmptyFiles_LockFilesStayEmulated(t *testing.T) {
	srv, ms, _, cleanup := setupTestWebDAVServerWithDB(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("PUT", "/Backups/lock_123", bytes.NewReader(nil)))
	if rec.Code >= 300 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	if vf, _ := ms.GetVirtualEmptyFile(200, "lock_123"); vf == nil {
		t.Fatal("el lock debe seguir emulado")
	}
	if m, _ := ms.GetMediaByFolderAndName(200, "lock_123"); m != nil {
		t.Fatalf("el lock no debe subirse: %+v", m)
	}
}

// Los vacíos que seguían emulados (de versiones anteriores o del manifiesto) se suben
// a la nube; si ya hay un archivo real con ese nombre, solo se quita el emulado. Los
// de bloqueo no se tocan.
func TestRealEmptyFiles_MigratesEmulated(t *testing.T) {
	srv, ms, _, cleanup := setupTestWebDAVServerWithDB(t)
	defer cleanup()

	const mod = "20260101T000000Z"
	for _, name := range []string{"v1.cformat", "ya-real.txt", "lock_9"} {
		if err := ms.UpsertVirtualEmptyFile(200, name, mod); err != nil {
			t.Fatal(err)
		}
	}
	// ya-real.txt ya está en la nube (subido en un arranque anterior); el emulado es
	// como si lo hubiera resucitado un manifiesto viejo.
	if err := ms.UpsertMedia(sapi.MediaItem{ID: "777", Name: "ya-real.txt", Size: 1, FolderID: 200}); err != nil {
		t.Fatal(err)
	}

	srv.fs.emptyFileManager.migrateToCloud()

	if vf, _ := ms.GetVirtualEmptyFile(200, "v1.cformat"); vf != nil {
		t.Fatal("v1.cformat debe dejar de estar emulado")
	}
	if m, _ := ms.GetMediaByFolderAndName(200, "v1.cformat"); m == nil {
		t.Fatal("v1.cformat debe estar en la nube")
	}
	if vf, _ := ms.GetVirtualEmptyFile(200, "ya-real.txt"); vf != nil {
		t.Fatal("ya-real.txt: debe quitarse el emulado")
	}
	if m, _ := ms.GetMediaByFolderAndName(200, "ya-real.txt"); m == nil || m.Size != 1 {
		t.Fatalf("ya-real.txt no debe sustituirse por uno vacío: %+v", m)
	}
	if vf, _ := ms.GetVirtualEmptyFile(200, "lock_9"); vf == nil {
		t.Fatal("el lock debe seguir emulado")
	}
}

// Vaciar un archivo con contenido: O2 no admite sobrescribirlo con 0 bytes
// (MED-1049), así que se sube uno nuevo vacío y el anterior va a la papelera.
func TestRealEmptyFiles_EmptyingExistingUploadsNew(t *testing.T) {
	srv, ms, _, cleanup := setupTestWebDAVServerWithDB(t)
	defer cleanup()
	if err := ms.UpsertMedia(sapi.MediaItem{ID: "777", Name: "lleno.txt", Size: 4, FolderID: 200}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("PUT", "/Backups/lleno.txt", bytes.NewReader(nil)))
	if rec.Code >= 300 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	if old, _ := ms.GetMediaByID("777"); old != nil {
		t.Fatalf("el anterior debe ir a la papelera: %+v", old)
	}
	m, _ := ms.GetMediaByFolderAndName(200, "lleno.txt")
	if m == nil || m.ID == "777" || m.Size != 0 {
		t.Fatalf("debe quedar uno nuevo de 0 bytes: %+v", m)
	}
}

// Una cuenta limpia que sube archivos normales o de 0 bytes no debe crear
// .movistar-webdav-proxy ni empty-files.json.
func TestEmptyFiles_CleanAccountDoesNotCreateManifestFolder(t *testing.T) {
	var createdInternalFolder atomic.Int32
	var uploadedManifest atomic.Int32

	mockSAPI := newShimServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		action := r.URL.Query().Get("action")
		switch {
		case p == "/sapi/media/folder" && (action == "save" || action == "create"):
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), ProxyInternalDir) {
				createdInternalFolder.Add(1)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": map[string]interface{}{"id": 999, "name": "folder"}})
		case p == "/sapi/upload" && action == "save":
			if err := r.ParseMultipartForm(10 << 20); err == nil && strings.Contains(r.FormValue("data"), ManifestFileName) {
				uploadedManifest.Add(1)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": map[string]interface{}{"id": "888", "name": "file", "url": "/sapi/media/content?id=888"}})
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer mockSAPI.Close()

	client, err := sapi.NewClient(config.AccountConfig{Provider: "movistar", AccessToken: "a", RefreshToken: "r", ValidationKey: "vk"})
	if err != nil {
		t.Fatal(err)
	}
	client.SetBaseURLs(mockSAPI.URL+"/sapi", mockSAPI.URL)
	ms, err := cache.NewMetadataStore(filepath.Join(t.TempDir(), "clean.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
	_ = ms.SetInitialSync("cursor-1")
	_ = ms.UpsertFolder(sapi.FolderItem{ID: 100, Name: "/", Magic: true})
	_ = ms.UpsertFolder(sapi.FolderItem{ID: 200, Name: "Backups", ParentID: 100})

	srv := NewServerWithAuth(client, config.AuthConfig{AuthDisabled: true})
	srv.SetMetadataStore(ms)
	srv.FS().BootstrapEmptyFiles()

	for _, tc := range []struct {
		path string
		body []byte
	}{
		{"/Backups/normal.txt", []byte("hola")},
		{"/Backups/vacio.txt", nil},
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("PUT", tc.path, bytes.NewReader(tc.body)))
		if rec.Code >= 300 {
			t.Fatalf("PUT %s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}

	srv.FS().emptyFileManager.SaveManifest()

	if createdInternalFolder.Load() != 0 {
		t.Fatalf("no debía crearse la carpeta %s, creaciones=%d", ProxyInternalDir, createdInternalFolder.Load())
	}
	if uploadedManifest.Load() != 0 {
		t.Fatalf("no debía subirse %s, subidas=%d", ManifestFileName, uploadedManifest.Load())
	}
	if f, _ := ms.GetFolderByParentAndName(100, ProxyInternalDir); f != nil {
		t.Fatalf("no debía existir %s en SQLite: %+v", ProxyInternalDir, f)
	}
}

// Al migrar el último archivo legado (o guardar el manifiesto vacío tras migrarlo),
// se eliminan tanto empty-files.json como la carpeta .movistar-webdav-proxy.
func TestEmptyFiles_MigratingLastLegacyEntryDeletesManifestAndFolder(t *testing.T) {
	var deletedManifest atomic.Int32
	var deletedFolder atomic.Int32

	mockSAPI := newShimServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		action := r.URL.Query().Get("action")
		switch {
		case (strings.HasPrefix(p, "/sapi/media/") && action == "delete") || (p == "/sapi/media" && action == "softdelete"):
			if strings.Contains(r.URL.RawQuery, "manifest-1") {
				deletedManifest.Add(1)
			}
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case strings.Contains(p, "/sapi/media/folder") && (action == "delete" || action == "softdelete"):
			if strings.Contains(r.URL.RawQuery, "150") {
				deletedFolder.Add(1)
			}
			_, _ = w.Write([]byte(`{"success":true}`))
		case p == "/sapi/media" && action == "get":
			_, _ = w.Write([]byte(`{"data":{"media":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer mockSAPI.Close()

	client, err := sapi.NewClient(config.AccountConfig{Provider: "movistar", AccessToken: "a", RefreshToken: "r", ValidationKey: "vk"})
	if err != nil {
		t.Fatal(err)
	}
	client.SetBaseURLs(mockSAPI.URL+"/sapi", mockSAPI.URL)
	ms, err := cache.NewMetadataStore(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()

	_ = ms.SetInitialSync("cursor-1")
	_ = ms.UpsertFolder(sapi.FolderItem{ID: 100, Name: "/", Magic: true})
	_ = ms.UpsertFolder(sapi.FolderItem{ID: 150, Name: ProxyInternalDir, ParentID: 100})
	_ = ms.UpsertMedia(sapi.MediaItem{ID: "manifest-1", Name: ManifestFileName, FolderID: 150, Size: 64})
	_ = ms.UpsertFolder(sapi.FolderItem{ID: 200, Name: "Backups", ParentID: 100})
	_ = ms.UpsertVirtualEmptyFile(200, "legado.cinfo", "20260101T000000Z")
	_ = ms.SetSyncState(emptyFilesCloudKey, "manifest-1:oldhash")

	srv := NewServerWithAuth(client, config.AuthConfig{AuthDisabled: true})
	srv.SetMetadataStore(ms)
	efm := srv.FS().emptyFileManager
	efm.bootstrapped.Store(true)

	efm.migrateToCloud()
	efm.SaveManifest()

	if vf, _ := ms.GetVirtualEmptyFile(200, "legado.cinfo"); vf != nil {
		t.Fatal("legado.cinfo debía haberse migrado fuera de virtual_empty_files")
	}
	if m, _ := ms.GetMediaByFolderAndName(200, "legado.cinfo"); m == nil {
		t.Fatal("legado.cinfo debía haberse subido a la nube")
	}
	if deletedManifest.Load() != 1 {
		t.Fatalf("esperaba 1 borrado de %s en SAPI, hubo %d", ManifestFileName, deletedManifest.Load())
	}
	if deletedFolder.Load() != 1 {
		t.Fatalf("esperaba 1 borrado de carpeta %s en SAPI, hubo %d", ProxyInternalDir, deletedFolder.Load())
	}
	if m, _ := ms.GetMediaByID("manifest-1"); m != nil {
		t.Fatalf("manifest-1 debía haberse borrado de SQLite: %+v", m)
	}
	if f, _ := ms.GetFolderByParentAndName(100, ProxyInternalDir); f != nil {
		t.Fatalf("carpeta interna debía haberse borrado de SQLite: %+v", f)
	}
	if v, _ := ms.GetSyncState(emptyFilesCloudKey); v != "" {
		t.Fatalf("emptyFilesCloudKey debía quedar vacío, got %q", v)
	}
	if v, _ := ms.GetSyncState(emptyFilesDirtyKey); v == "1" {
		t.Fatal("emptyFilesDirtyKey no debía quedar sucio")
	}
}

type stubWebSession struct{}

func (stubWebSession) CheckLogin(context.Context) bool { return true }
func (stubWebSession) LoggedIn() bool                  { return true }

// En modo web, los archivos de 0 bytes (salvo bloqueos efímeros) también se suben
// directamente a la nube en lugar de emularse.
func TestEmptyFiles_WebModeUploadsZeroByteDirectly(t *testing.T) {
	var multipartUploads atomic.Int32
	mockSAPI := newShimServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/sapi/upload" && r.URL.Query().Get("action") == "save" {
			multipartUploads.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"data": map[string]interface{}{"id": "web-empty-1", "name": "web_vacio.txt", "size": 0},
			})
			return
		}
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer mockSAPI.Close()

	client, err := sapi.NewClient(config.AccountConfig{Provider: "movistar", AccessToken: "a", RefreshToken: "r", ValidationKey: "vk"})
	if err != nil {
		t.Fatal(err)
	}
	client.SetBaseURLs(mockSAPI.URL+"/sapi", mockSAPI.URL)
	client.EnableWebSession(stubWebSession{}, http.DefaultTransport)

	ms, err := cache.NewMetadataStore(filepath.Join(t.TempDir(), "webmode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
	_ = ms.SetInitialSync("cursor-1")
	_ = ms.UpsertFolder(sapi.FolderItem{ID: 100, Name: "/", Magic: true})
	_ = ms.UpsertFolder(sapi.FolderItem{ID: 200, Name: "Backups", ParentID: 100})

	srv := NewServerWithAuth(client, config.AuthConfig{AuthDisabled: true})
	srv.SetMetadataStore(ms)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("PUT", "/Backups/web_vacio.txt", bytes.NewReader(nil)))
	if rec.Code >= 300 {
		t.Fatalf("PUT en modo web: %d %s", rec.Code, rec.Body.String())
	}
	if multipartUploads.Load() != 1 {
		t.Fatalf("esperaba 1 subida directa en modo web, hubo %d", multipartUploads.Load())
	}
	if vf, _ := ms.GetVirtualEmptyFile(200, "web_vacio.txt"); vf != nil {
		t.Fatalf("no debía quedar emulado en modo web: %+v", vf)
	}
	if m, _ := ms.GetMediaByFolderAndName(200, "web_vacio.txt"); m == nil || m.Size != 0 {
		t.Fatalf("debía guardarse en SQLite como archivo real de 0 bytes: %+v", m)
	}
}
