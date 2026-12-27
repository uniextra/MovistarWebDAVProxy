package webdav

import (
	"errors"
	"net/http"
	"time"

	"movistar-webdav-proxy/internal/cache"
	"movistar-webdav-proxy/internal/logger"
	"movistar-webdav-proxy/internal/sapi"
)

// La app no lista carpetas en la nube: pide los cambios (profile/changes), lee por ID lo
// nuevo y responde con su base local. Donde se habla como ella (sapi.OfficialClient) el
// proxy hace lo mismo. Sin base local (SQLite desactivada) se sigue listando.

const (
	// officialSyncWait: lo que espera una petición a que termine una sincronización.
	officialSyncWait = 20 * time.Second
	// officialSyncCooldown: separación mínima entre sincronizaciones pedidas por búsquedas.
	officialSyncCooldown = 15 * time.Second
)

// errMetadataPending: aún no se sabe qué hay en la nube. No es os.ErrNotExist a propósito:
// un cliente de sincronización borraría o duplicaría archivos.
var errMetadataPending = errors.New("la sincronización inicial de metadatos no ha terminado")

// officialListing devuelve la base local si las consultas van por ella, o nil.
func (mfs *MovistarFS) officialListing() *cache.MetadataStore {
	if mfs == nil || mfs.client == nil || !mfs.client.OfficialClient() {
		return nil
	}
	return mfs.MetadataStore()
}

// syncOfficial pide los cambios a la nube y espera a tenerlos en la base local. Las
// llamadas simultáneas comparten una; con force=false, una reciente vale.
func (mfs *MovistarFS) syncOfficial(ms *cache.MetadataStore, force bool) error {
	done := make(chan error, 1)
	go func() {
		_, err := mfs.sf.Do("sync-oficial", func() (interface{}, error) {
			mfs.officialSyncMu.Lock()
			last, lastErr := mfs.officialSyncAt, mfs.officialSyncErr
			mfs.officialSyncMu.Unlock()
			if (!force || lastErr != nil) && time.Since(last) < officialSyncCooldown {
				return nil, lastErr
			}
			changed, err := ms.SyncChangesWait(mfs.client)
			mfs.officialSyncMu.Lock()
			mfs.officialSyncAt, mfs.officialSyncErr = time.Now(), err
			mfs.officialSyncMu.Unlock()
			if err != nil {
				logger.Log("[Metadata] ⚠️ No se pudieron pedir los cambios a la nube: %v", err)
				return nil, err
			}
			mfs.RecordSyncTime(time.Now())
			if changed > 0 {
				mfs.InvalidateCache(0)
			}
			return nil, nil
		})
		done <- err
	}()
	timer := time.NewTimer(officialSyncWait)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return errMetadataPending
	}
}

// waitInitialSync espera, con límite, a la sincronización inicial.
func (mfs *MovistarFS) waitInitialSync(ms *cache.MetadataStore) error {
	if ms.HasInitialSync() {
		return nil
	}
	if err := mfs.syncOfficial(ms, false); err != nil {
		return err
	}
	if !ms.HasInitialSync() {
		return errMetadataPending
	}
	return nil
}

// cloudMediaInFolder devuelve los archivos que hay ahora en una carpeta de la nube.
func (mfs *MovistarFS) cloudMediaInFolder(folderID int64) ([]sapi.MediaItem, error) {
	ms := mfs.officialListing()
	if ms == nil {
		return mfs.client.ListAllMediaInFolder(folderID)
	}
	if err := mfs.syncOfficial(ms, true); err != nil {
		return nil, err
	}
	return ms.ListMediaInFolder(folderID)
}

// rejectUntilInitialSync responde 503 + Retry-After mientras no se conozca el contenido
// de la nube. Devuelve true si ha respondido.
func (s *Server) rejectUntilInitialSync(w http.ResponseWriter, method string) bool {
	if method == http.MethodOptions || s.fs == nil {
		return false
	}
	ms := s.fs.officialListing()
	if ms == nil || !s.fs.client.HasCredentials() {
		return false
	}
	if err := s.fs.waitInitialSync(ms); err == nil {
		return false
	}
	w.Header().Set("Retry-After", "30")
	http.Error(w, "Initial cloud metadata sync in progress; retry later", http.StatusServiceUnavailable)
	return true
}
