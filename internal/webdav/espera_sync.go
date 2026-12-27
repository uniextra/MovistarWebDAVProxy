package webdav

// SyncBackoffFactor dice por cuánto se multiplica el intervalo de sincronización tras
// failures fallos seguidos: 2, 4, 8 y como mucho 15. El exponente se limita antes de
// calcular: con 63 fallos o más (unas 15 h sin red) 1<<failures desborda, la espera
// salía 0 o negativa y se llamaba a Movistar sin pausa.
func SyncBackoffFactor(failures int) int {
	return min(1<<max(0, min(failures, 4)), 15)
}
