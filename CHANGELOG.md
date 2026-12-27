# Changelog

Todos los cambios notables en **Movistar / O2 Cloud WebDAV Proxy** se documentan en este archivo. Para consultar las notas compiladas de cada versión publicada, revisa también las [GitHub Releases](https://github.com/uniextra/MovistarWebDAVProxy/releases).

## [Sin publicar]

### 🖥️ Perfil `desktop`: consultas como la app oficial (`internal/sapi`, `internal/auth`)
- Comparado con el ejecutable de Movistar Cloud 32.1.3 para macOS. Solo cambia donde se habla como la app (`SAPI_OFFICIAL_CLIENT`); el perfil `browser` y el modo web envían lo mismo que antes.
- **Archivos por ID:** sin `origin=omh,dropbox`, con los campos de la app y los ID como números.
- **JSON:** `Content-Type: application/json`, sin `;charset=UTF-8`, al consultar archivos y carpetas por ID y el estado de validación.
- **Login:** `Content-Type` de formulario y `Connection: Keep-Alive`.
- **Reanudar una descarga:** rango cerrado (`bytes=10-99`) cuando se conoce el tamaño.
- **Reintento tras renovar la sesión:** la URL conserva el orden y las comas; solo cambia la `validationkey`.
- **Listados:** en vez de listar carpetas se piden los cambios (`profile/changes`) y se responde con la base local. Hasta acabar la primera sincronización, el WebDAV responde `503` con `Retry-After`, no un listado a medias.
- **Renovar la sesión:** sin cargar antes `clientoauth.html` (la app solo lo hace al vincular) y con la fecha real del token aunque haya vencido.
- **Vincular con Movistar:** el código se canjea con las claves solo en el cuerpo. Con O2 no cambia.
- **Carpetas por ID:** con los `fields` de la app; si O2 omitiera entonces `parentid`, se repite sin ellos.
- **`COPY`:** descarga y vuelve a subir; la app no tiene copia en la nube. Con `SAPI_OFFICIAL_CLIENT=false` y en modo web se sigue copiando en la nube.
- **Cabeceras:** orden y mayúsculas del cliente oficial y `Accept-Encoding: gzip, deflate`.

### 🖥️ Panel web
- **Mostrar y copiar las credenciales WebDAV:** los botones llamaban a funciones que no existían (`copyDav is not defined`). La contraseña solo se envía al pulsar «Mostrar» o «Copiar», y solo si el panel pide contraseña.
- **Límite de subida:** campo numérico en MB/s (antes, `20` sin la «M» se tomaba como 20 bytes por segundo), con el límite activo resaltado.
- «Sin copia en curso» pasa a «Sin actividad».

### 🌐 Sesión web (`internal/webclient`)
- **`/web-relogin/`:** nuevo inicio de sesión en un contexto aislado del navegador, sin cerrar el actual ni cortar las transferencias. La sesión nueva se comprueba con SAPI antes de adoptarla.
- **La `PLC` («No cerrar sesión») nunca se borra tras renovaciones fallidas:** se reintenta cada 10 minutos.
- **Chromium:**
  - un solo relanzamiento a la vez (antes podían quedar procesos huérfanos);
  - plazo en las llamadas desde la pestaña;
  - modo ahorrador;
  - User-Agent normal en vez de `HeadlessChrome`.

### 🚀 Subidas y red (comunes a los dos modos)
- **Cola común de subidas para todas las vías:**
  - prioridad para las normales sobre las masivas (`X-Upload-Priority: bulk`);
  - RAM ajustada a la memoria libre (`WEBDAV_QUEUE_RAM_MB`) y disco opcional (`WEBDAV_QUEUE_DISK_MB`);
  - contrapresión hacia el cliente cuando está llena.
  - Con copia local, el flujo solo arranca si el turno está libre al momento, así que se mantiene el arreglo del interbloqueo restic → rclone.
- **`WEBDAV_UPLOAD_SPOOL`** (`true` por defecto en todos los modos): con `false`, subida en flujo directo sin nada en disco, y un fallo responde `503` para que el cliente la repita.
- **Límite de subida en caliente** (`WEBDAV_UPLOAD_BWLIMIT` o el panel).
- **Caché SQLite** del contenido de los archivos diminutos, para listados en frío rápidos, y caché de archivos pequeños con tope (`WEBDAV_SMALLFILE_CACHE_MB`).
- **`TCP_USER_TIMEOUT` de 60 s** en todas las conexiones salientes (Linux).
- **ChaCha20-Poly1305 delante de AES-GCM** en procesadores sin AES por hardware, como Chrome (`TLS_PREFER_CHACHA`). En el perfil `desktop` solo se aplica con `TLS_PREFER_CHACHA=true`, para no tocar la huella del cliente oficial.

### 📤 Subida web multipart (`internal/sapi`)
- **Envío `chunked`:** con `Content-Length`, Movistar se queda callado ante un archivo que pasa del límite de la cuenta; sin él, responde `MED-1048` al instante.
- **Subidas paradas:** se cortan si Movistar deja de leer 60 s.
- **Nombres de más de 255 caracteres:** se rechazan con `400`.

### 🔔 Telegram (`internal/notifier`, `cmd/server/alerts.go`)
- **Transporte propio solo HTTP/1.1 y reintento de los envíos con fallo de red:** con HTTP/2 todos los envíos compartían una conexión y, si moría sin notarse (corte de red), los avisos y su reintento caducaban en ella.
- **Mensajes en HTML con escapado** y configuración desde el panel también en modo web.
- **Alertas nuevas:**
  - sesión web perdida y recuperada;
  - rechazo por tamaño (`MED-1048`) con el límite detectado;
  - límite de carpetas (`FOL-1035`);
  - ráfagas de errores de escritura;
  - fin o corte de la copia de un cliente.

### 📊 Panel e informe de copias
- **Actividad en curso en tiempo real** (Server-Sent Events): subidas, lecturas y cola.
- **Informe de copias desde el cliente (`POST /.nube-estado`):**
  - un cliente rclone manda su `core/stats` y el panel muestra el progreso total;
  - al terminar o cortarse, Telegram recibe un bloque por carpeta enviada con los fallos desglosados;
  - documentado con un ejemplo en [docs/configuration.md](docs/configuration.md#-9-conexiones-e-informe-de-copias).

## [v2.6.8] - 2026-11-16

### 🛠️ Resiliencia en Subidas Largas de Hyper Backup (`HTTP 401` tras 1h)
- **Reintento automático ante `HTTP 401` en `UploadFileToFolder` (`internal/sapi/client.go`):**
  - Cuando una subida en streaming recibe `401`, rebobina el `io.ReadSeeker` y reintenta con la sesión renovada (escalando al Paso 2 `refreshSessionWithMode(true)` si el Paso 1 no fue suficiente), evitando abortar copias largas de Synology Hyper Backup.
  - En `doRequestLocked`, evita lanzar una renovación redundante cuando `processSAPIResponse` ya rotó credenciales por cabecera.
- **Ventana deslizante de `LastRefreshDate` y Paso 1 en `RefreshSession` (`internal/sapi/client.go`, `internal/auth/oauth.go`):**
  - `processSAPIResponse` actualiza `LastRefreshDate` durante peticiones `2xx` activas cada > 25 min para no exceder la ventana de 3600 s (`expiresin`) en SAPI, e impide que cookies del host `upload.*` sobrescriban una `JSESSIONID` activa de SAPI.
  - `RefreshSession` usa un `LastRefreshDate` fresco en el Paso 1 cuando el anterior supera 45 min, acepta la sesión renovada, rellena `LastRefreshDate` desde `ResponseTime` y registra en los logs por qué el Paso 1 escala al Paso 2.
- **`RefreshOAuthToken` conforme a RFC 6749 §2.3.1 (`internal/auth/oauth.go`):**
  - Envía primero `Authorization: Basic` sin duplicar credenciales en el cuerpo (con fallback automático incluyéndolas si falla) e incluye el resumen sanitizado del error real devuelto por `apiseg.telefonica.es`.
- **Logs limpios ante respuestas HTML (`internal/sapi/client.go`, `internal/sapi/changes.go`):**
  - Nuevo helper `summarizeHTTPErrorBody` en `UploadFileToFolder`, `GetMediaByIDs` y `GetFoldersByIDs` para resumir páginas HTML SPA de 95 KB (p. ej. `HTML error page (title="Movistar Cloud", ... bytes)`) en lugar de volcar el HTML completo al log.

## [v2.6.7] - 2026-11-16

### 🎨 Modo oscuro en pantalla de login (PR `#51`)
- Añadido script de gestión automática/manual de tema oscuro en `internal/webui/templates/login.html`.

## [v2.5.6] - 2026-11-16

### 🔔 Notificaciones Globales de Telegram y Diagnóstico de User-Agent (PR `#53`)
- **Notificador global de Telegram (`internal/notifier/telegram.go`, `cmd/server/main.go`, `internal/webui/server.go`):**
  - Instancia global `notifier.Default` inicializada automáticamente desde `TELEGRAM_BOT_TOKEN` y `TELEGRAM_CHAT_ID` al arrancar, sin esperar a abrir el panel web.
  - Prioridad para las credenciales guardadas en `/app/tokens` al cargar la cuenta, con fallback automático a las variables de entorno de Docker si se limpia o desvincula la cuenta.
  - Nuevas funciones `Send` y `Alert` / `SendAlert` con control antispam de 1 hora independiente por clave (`lastAlerts`) y notificaciones automáticas de arranque (`WebDAV Proxy iniciado`), cuenta sin vincular / sesión web no iniciada y fallos críticos (SAPI / Chromium).
- **Logs de `User-Agent` al inicio (`internal/auth/oauth.go`, `cmd/server/main.go`):**
  - Añadidas `GetSAPIUserAgentInfo` y `GetDesktopUserAgentInfo` para registrar en el arranque (en modo estándar) si `SAPI_USER_AGENT` y `DESKTOP_USER_AGENT` usan su valor por defecto o uno personalizado, facilitando el diagnóstico ante errores `401`/`403`.
- **Documentación y Compose (`README.md`, `docs/configuration.md`, `docs/backup-clients.md`, `docs/network-drive.md`, `docker-compose.yml`, `docker-compose.web.yml`):**
  - Reestructurado el `README.md` para facilitar la primera integración, actualizados los archivos YAML con `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID` y `TOKENS_ENCRYPTION_KEY`, y separados los detalles técnicos avanzados en `docs/configuration.md` y `docs/backup-clients.md`.

## [v2.5.5] - 2026-11-16

### 🛡️ Bypass de CloudFront WAF (401 de 0 bytes) y Sesión SAPI (PR `#52`, `#49`)
- **Sanitización de `X-deviceid` (`auth.SanitizeDeviceID`):** normaliza identificadores `fol-...` (eliminando `+`, `/`, `=`) al formato `web-...` en `GenerateDeviceID`, `sapiLoginOAuthRequest`, `handleCompleteLogin` y `doRequestLocked`, evitando los descartes `HTTP 401` vacíos de CloudFront WAF.
- **Huella de navegador alineada (`SAPIUserAgent`):** restaurado a `Chrome/133.0.0.0` (coincidente con la huella uTLS `Chrome-133`) junto con `Referer`, `X-Requested-With: XMLHttpRequest` y `Accept-Language`.
- **Inicialización y renovación de sesión SAPI sin quemar tokens:**
  - `sapiLoginOAuthRequest` conserva las cookies del `client.Jar` cuando `/sapi/login/oauth` responde `200 OK` HTML sin `Set-Cookie`, evitando llamadas repetidas que consumían el login.
  - `processSAPIResponse` ignora `Set-Cookie` en respuestas `>= 400` y `NewClient` prescinde del `CookieJar` automático para no capturar `JSESSIONID` anónimas de páginas de error `401` ni enviar cookies duplicadas.
  - Unificado el flujo de `SAPILoginOAuth` para Movistar y O2, con cooldown `< 30s` aplicado solo a la rotación de `RefreshOAuthToken` cuando ya existe sesión activa y escalado automático si el reintento sigue devolviendo `401`.
- **Tests CI (`waf_headers_ci_test.go`, `oauth_provider_test.go`, `server_test.go`):** añadidas pruebas de regresión para cabecera WAF, respuesta HTML de `/sapi/login/oauth`, filtrado de cookies en `401` y conservación de `JSESSIONID`.

## [v2.5.4] - 2026-11-15

### 🔐 Corrección del flujo de cierre de sesión y Basic Auth en WebUI (PR `#47`)
- **Navegación HTML vs. API (`internal/webui/server.go`):** las peticiones de navegación del navegador (`Accept: text/html`) requieren sesión activa por cookie y redirigen a `/login` si no la tienen, evitando bucles con cabeceras residuales de Basic Auth (reservada para clientes no interactivos/API).
- **`/login` y `/logout`:** `/login` comprueba la cookie de sesión en `GET`/`HEAD` y `/logout` limpia siempre la cookie de sesión.
- **Botón de cierre de sesión (`internal/webui/templates/index.html`):** navega directamente a `/logout` (deshabilitando el botón para evitar clics repetidos) y añade `type="button"` / `pointer-events-none`.
- **Tests (`internal/webui/server_test.go`):** añadidas pruebas para el flujo de logout, navegación directa y prevención de bucle con Basic Auth residual.

## [v2.5.3] - 2026-11-15

### 🔒 Seguridad WebUI, `DESKTOP_USER_AGENT` y modo oscuro en login (PR `#43`)
- **Cabeceras de seguridad y protección CSRF (`internal/webui/server.go`):** añadidas `base-uri 'self'` y `form-action 'self'` al `Content-Security-Policy`, cabeceras `Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin` y `Permissions-Policy`, además de bloqueo de peticiones `Sec-Fetch-Site: cross-site` en métodos que modifican estado (`POST`, `PUT`, `DELETE`, `PATCH`).
- **User-Agent configurable (`DESKTOP_USER_AGENT`):** añadido `GetDesktopUserAgent()` en `internal/auth/oauth.go` para permitir sobreescribir el `User-Agent` en `ExchangeCodeForTokens` y `RefreshOAuthToken`.
- **Plantillas WebUI (`login.html`, `index.html`):** añadido soporte de modo oscuro y favicon en `login.html`, y carga de fuentes/Tailwind con `crossorigin` y `referrerpolicy="no-referrer"` sin `@import` externo.

## [v2.5.2] - 2026-11-15

### 🔄 Paridad entre modo normal (OAuth) y modo web (`#41`)
- **Descargas de archivos recién subidos o con URL caducada (`#41`):** unificados `downloadRange` y `OpenFile` (`waitForDownloadURL`) para ambos modos. Las lecturas inmediatas tras `PUT` esperan a que SAPI indexe la URL (respetando el backoff ante errores) y las respuestas con cuerpo vacío o rango ignorado renuevan la URL vía `GetMediaByID` en lugar de devolver `503`.
- **Copia en la nube (`COPY`):** `tryServerCopy` (`/media/file?action=copy`) habilitado también en modo normal, con fallback automático a descarga y re-subida si el archivo aún se está indexando (`MED-1032`) o el servidor lo rechaza.
- **Validación al mover (`MOVE`):** ante `MED-1017`, `UpdateMedia`/`MoveFile` sondea `get-validation-status` también en modo normal antes de reintentar.
- **Borrados unificados (`DELETE`):** `DeleteFolder` y `DeleteFile` intentan primero los endpoints modernos (`softdelete` / `/media/<tipo>?action=delete&softdelete=true`) en ambos modos y hacen fallback a los legacy si el servidor los rechaza.
- **Límites de transferencia por defecto:** `TransferLimits` pasa a **4 descargas / 2 subidas** por defecto para ambos modos (`WEBDAV_MAX_DOWNLOADS`, `WEBDAV_MAX_UPLOADS`).

### 🛠️ Correcciones
- **Subidas (`UploadFileToFolder`):** reintentos ante errores transitorios `HTTP >= 500`, `MED-1048` y `PAPI-0000`.
- **Hyper Backup (`@writer` `.cinfo`):** `isEphemeralEmptyFile` solo purga bloqueos y `@reader`, conservando los archivos de estado `.cinfo` dentro de `@writer`.
- **Transferencias WebDAV (`transferWriter.WriteHeader`):** propagación limpia de cabeceras en respuestas en streaming.

## [v2.5.1] - 2026-11-15

### 🛡️ Resiliencia ante WAF (403) y Subidas Masivas/Grandes (`#26`, PR `#44`)
- **Circuit breaker por servidor (`waf_breaker.go`):** al primer `403` de CloudFront, el proxy pausa las llamadas a ese servidor durante 10 min (duplicando el tiempo hasta 2 h si persiste) y responde `503 + Retry-After` a las escrituras que lo necesitan, evitando ráfagas de reintentos que alargan el bloqueo. Los servidores de API (`sapi`) y de subidas (`upload.*`) tienen frenos independientes para que un bloqueo en la API no detenga las subidas.
- **0 llamadas previas a la API en subidas nuevas:** cuando SQLite ya completó su sincronización inicial, la comprobación previa al `PUT` y en `MKCOL` se resuelve en local (ahorrando 2 llamadas por archivo), y la URL de descarga se consulta solo en la primera lectura (`resolveURL`) en lugar de en cada `PROPFIND` tras el `PUT`.
- **Renovación de sesión en subidas (`401`):** si una subida en streaming recibe `401`, renueva la sesión aunque el breaker de la API esté en pausa.
- **Timeout de respuesta en subidas grandes (`UPLOAD_RESPONSE_TIMEOUT_SEC`):** ampliado a **300 s (5 min)** por defecto para evitar cortes a los 60 s cuando Movistar/O2 tarda en confirmar archivos de cientos de MB.
- **`DeleteFile`:** deja de reintentar `403` si el breaker del WAF ya está activo.

## [v2.5.0] - 2026-11-15

### 🌐 Modo web opcional (`WEB_SESSION=true`, imagen `Dockerfile.web`)

- **Qué es:** alternativa al inicio de sesión del cliente de escritorio. Un Chromium sin pantalla guarda la sesión de la web oficial (`micloud.movistar.es`) y las llamadas a SAPI se hacen desde esa pestaña, con sus cookies, `validationkey` y `X-deviceid: web-…`. Las subidas van directas a `upload.*` con las cookies de la sesión y las descargas por la URL firmada (con `Range`).
- **Por qué:** cuando CloudFront bloquea el cliente OAuth `omh windows client` (403) o el emparejamiento por SMS no funciona, la web sigue funcionando. Imagen y `docker-compose.web.yml` aparte: el modo normal y su imagen de ~20 MB no cambian.
- **Inicio de sesión desde el panel:** `/web-login/` muestra la pestaña del Chromium (captura, ratón y teclado) para entrar como en la web. Tarjeta **Sesión web** en el panel.
- **Renovación automática:** la sesión (`JSESSIONID`) caduca a las 24 h aunque haya actividad. Con «No cerrar sesión» Movistar deja una cookie `PLC` (~90 días) con la que la web reentra sola; el proxy renueva la sesión una hora antes (`WEB_SESSION_RENEW_BEFORE`) con las demás llamadas en espera, porque la `PLC` rota en cada uso y el uso simultáneo la anula.
- **Como la web:** `acceptasynchronous=true` solo en subidas de más de 200 MiB (`minAsyncUploadFileSizeBytes`); ante `MED-1017` se consulta `get-validation-status`; borrados con `/media/<tipo>?action=delete&softdelete=true` y `/media/folder?action=softdelete` con su cuerpo JSON (y la llamada genérica si se rechazan); `COPY` de WebDAV con la copia en la nube (`/media/file?action=copy`); 2 subidas y 4 descargas simultáneas (`WEBDAV_MAX_UPLOADS`, `WEBDAV_MAX_DOWNLOADS`).
- **URLs firmadas caducadas:** una lectura por rangos con la URL caducada (403, rango ignorado o cuerpo vacío) pide otra URL y reintenta; antes una lectura larga se colgaba tras unas horas.
- **Papelera:** vaciado periódico opcional (`WEB_TRASH_EMPTY_EVERY`, desactivado por defecto).
- **Opciones de la cuenta:** el panel muestra lo que la web lee de `/system/information` (tamaño máximo, límites `FOL-1036`, caducidad de la papelera).

### ⇅ Transferencias en el panel

- Tarjeta con las subidas a la nube y las descargas servidas en curso: nombre, porcentaje, velocidad y tiempo restante. Las lecturas por rangos de un mismo archivo se agrupan y, al terminar, siguen visibles 5 min como «en búfer» (un cliente que lee por rangos puede pasar minutos sin pedir datos).

### 📦 Documentación: configuración recomendada de rclone

- Sección nueva en el `README` con la configuración de `rclone` probada para archivos de más de 4 GB (`chunker` con `name_format = *-chunk###` y `transactions = norename`, sin renombrados ni `423 Locked`) y cifrado opcional con `crypt`, con las notas sobre comentarios en `rclone.conf`, remotos nuevos y la longitud de los nombres.

### 🛠️ Correcciones

- **Nombres de más de 255 caracteres:** SAPI no los rechaza: los guarda recortados a 255 y responde como si todo fuera bien. Con nombres cifrados (rclone `crypt`) el recortado ya no se puede descifrar y el archivo queda invisible, aunque el cliente lo dio por copiado. `PUT`, `MKCOL` y el destino de `MOVE`/`COPY` con un nombre de más de 255 caracteres reciben ahora `400` y el cliente informa del error.
- **`SQLITE_BUSY` con escrituras concurrentes:** los `PRAGMA` (`busy_timeout`, `journal_mode=WAL`, `synchronous`) se aplicaban solo a una conexión del pool; ahora van en el DSN y valen para todas. Test que reproducía el fallo.
- **`423 Locked` en peticiones simultáneas sobre la misma ruta** (p. ej. varios `MKCOL` de rclone): `x/net/webdav` pone un bloqueo implícito por petición; el sistema de bloqueos espera hasta 10 s a que se libere un bloqueo implícito en vez de fallar al instante.
- **`MED-1017` al mover un archivo recién subido:** hasta ~70 s de espera creciente (antes ~10 s, insuficiente para algunos archivos).
- **`UpdateFolder`** ya no da por buena una respuesta HTTP 200 con un error en el cuerpo; `FOL-1036` (límite de elementos al mover o borrar una carpeta) devuelve un error propio.
- **Registro:** los «no existe» de `PROPFIND`/`HEAD`/`GET` (comprobaciones normales de rclone y Duplicati antes de subir) ya no se registran como errores.
- **Panel:** modo oscuro (sigue al sistema o se elige con el botón).

## [v2.4.5] - 2026-11-15

### 🛠️ Caché y Sincronización de Metadatos (`#28`, PR `#42`)
- **Reanudación de sincronización inicial cortada:** si la sincronización inicial se interrumpe a mitad (por ejemplo por un `403` en un lote de `GetMediaByIDs`) dejando elementos en SQLite sin `last_sync_cursor`, el siguiente ciclo ya no salta el cursor a «ahora» ni da la caché por completa; vuelve a consultar desde `from=0` y descarga únicamente los IDs de carpetas y archivos que aún faltan en la base local (`filterMissing`).

## [v2.4.4] - 2026-11-14

### 🛠️ Synology Hyper Backup: Auto-healing de `Control/@writer` y carpetas reales
- **Auto-healing de estado (`#23`, PR `#40`):** al listar `Control/@writer`, si existe `seq_mapping` pero faltan los ficheros de 0 bytes `v1.cformat` o `v1.<seq_id>.-1.0.0.none.none.cinfo` (por reinicio del contenedor o expiración de caché), el proxy lee `MAX(CAST(seq_id AS INTEGER))` de `seq_mapping` y reconstruye ambos ficheros virtuales automáticamente en la caché SQLite.
- **Emulación local estricta a 0 bytes:** los archivos `> 0` bytes y las carpetas `@reader` se crean y suben a Movistar Cloud en lugar de emularse solo en RAM.

### 🔐 WebUI Login CSRF y Documentación
- **Login WebUI (`Referrer-Policy: same-origin`):** corregido el rechazo `Origen de solicitud no permitido (CSRF)` (`Origin: null`) al enviar el formulario `POST /login`, añadiendo también soporte `HEAD /login`.
- **Documentación (`README.md`):** documentado el uso opcional de `WEBDAV_TMPDIR=/app/tmp` junto con un volumen en disco para NAS con poca RAM.

## [v2.4.3] - 2026-11-13

### 🛠️ Evitar el bucle 401 y las rotaciones inútiles del refresh_token

- **Síntoma:** el canje de `refresh_token` devolvía tokens correctamente, pero el `SAPILoginOAuth` posterior seguía devolviendo 401. El proxy volvía a intentar el canje cada 30–60 s, rotando el refresh_token sin recuperar la sesión.
- **Corrección:** tras un canje correcto se reintenta el login SAPI hasta 3 veces **con los mismos tokens nuevos** (sin volver a rotar el refresh_token). Si SAPI sigue devolviendo 401, la sesión se marca como expirada y se pide revincular desde el panel web; KeepAlive y DeltaSync dejan de rotar credenciales automáticamente.
- **Recuperación:** en ese estado hay que volver a vincular la cuenta desde el panel. El proxy ya no entra en un bucle de refresh/401.

### 🔐 Compatibilidad con el cliente actual y rotación de credenciales

- **User-Agent SAPI configurable:** el transporte SAPI usa por defecto un User-Agent Edge; CloudFront bloquea el UA antiguo de la app Windows antes de llegar a Movistar. Se puede cambiar con `SAPI_USER_AGENT` sin recompilar.
- **Login OAuth directo:** se elimina la llamada inicial a `/sapi/login/oauth`, que el cliente de escritorio actual no referencia. Tras canjear el código se guardan los tokens y se usan directamente en las peticiones SAPI.
- **Rotación por cabecera:** las respuestas `Authorization` de SAPI se procesan incluso cuando la respuesta HTTP es `401`; si llegan tokens rotados, la petición se reintenta con ellos.
- **Hyper Backup:** `Control/@writer` se trata como estado persistente, mientras que `@reader` y los locks siguen efímeros. Esto conserva `sequence_id`, `seq_mapping` y `v1.cformat` y evita `cloud-seq-id [-1]`.

### 🖥️ Panel y operación

- Favicon local servido por `/favicon.ico`.
- El panel muestra el puerto WebDAV host desde `WEBDAV_HOST_PORT`.
- Eliminados el recuadro de Device ID y el importador de sesiones de Chrome.
- Añadidas `TELEGRAM_BOT_TOKEN` y `TELEGRAM_CHAT_ID` a la configuración Docker; el panel muestra Token enmascarado y Chat ID cuando están completos.

## [v2.4.2] - 2026-11-13

### 🛠️ Subidas HTTP 408 y renovación transitoria en DELETE

- **HTTP 408 al subir fragmentos grandes (`upload failed (408)`):** el host de subida devolvía `Server timeout waiting for the HTTP request from the client` al reutilizar una conexión keep-alive que ya había caducado. El transporte HTTP/1.1 de `upload.*` ahora usa `DisableKeepAlives` (conexión nueva por subida) y `UploadFileToFolder` reintenta 408 con `CloseIdleConnections()` y backoff cuando el cuerpo es replayable.
- **401/405 al borrar carpetas tras una renovación transitoria:** `RefreshSession` reintenta 2 veces adicionales los errores transitorios del `refresh_token` (no los 401/`invalid_grant`). El borrado de archivos y carpetas reintenta también si la renovación es transitoria y, si aun así falla, el handler DELETE responde **503 + `Retry-After: 30`** en lugar del 405 genérico de `x/net/webdav`, para que HyperBackup reintente sin marcar el repositorio como `broken`.
- **Tests añadidos:** reintento de subida tras 408 con servidor simulado, verificación de `DisableKeepAlives` y clasificación terminal/transitoria de errores de renovación.

## [v2.4.1] - 2026-11-12

### 🛠️ Corrección de PAPI-0000 al reescribir archivos vacíos y zona horaria de logs

- **PAPI-0000 / HTTP 405 en `storage_statistics.db.*` (HyperBackup):** cuando HyperBackup hacía un primer PUT de 0 bytes, el proxy emulaba el archivo y guardaba un ID `virtual:...`; el siguiente PUT con contenido reutilizaba ese ID virtual como `existingMediaID`, que SAPI rechazaba con `PAPI-0000: Unknown exception`. Ahora los IDs virtuales nunca se envían a SAPI (`sapiExistingID()`), el archivo real se sube como nuevo y se limpia la entrada virtual. Añadido test de regresión `TestVirtualEmptyFiles_OverwriteTransition`.
- **Hora de los logs:** el contenedor arrancaba en UTC y los logs mostraban una hora menos en España. El `Dockerfile` y `docker-compose.yml` fijan `TZ=Europe/Madrid` (configurable con `TZ`), por lo que los timestamps coinciden con la hora local.

## [v2.4.0] - 2026-11-12

### 🛡️ Huella TLS uTLS + HTTP/2 real: fin de los 403 de CloudFront WAF (Issue #26)

- **Causa raíz confirmada:** el ClientHello de `crypto/tls` de Go (JA3/JA4) era catalogado por AWS CloudFront WAF Bot Control como cliente automatizado, incluso enviando el `User-Agent` oficial (`omh windows client 32.0.7.1`). Los intentos previos (TLS 1.2 + HTTP/2, o HTTP/1.1 con el TLS de Go) seguían disparando 403 en ráfagas y descargas concurrentes.
- **Solución:** el transporte SAPI usa ahora `github.com/refraction-networking/utls` para emitir un ClientHello de navegador convencional (Chrome por defecto) y `http2.Transport` real para `micloud.movistar.es`; las subidas a `upload.micloud.movistar.es` siguen por HTTP/1.1. Esto elimina también el error `malformed HTTP response "\x00\x00\x12\x04..."` que aparecía cuando uTLS negociaba h2 pero el transporte hablaba HTTP/1.x.
- **Selección de huella configurable:** `UTLS_CLIENT_HELLO` (`chrome_auto` por defecto; `firefox_auto`, `safari_auto`, `ios`, `android`, `edge`, `chrome_120`, `golang`, `randomized`). El log de arranque muestra la huella activa: `[SAPI] 🔐 Huella TLS (uTLS): Chrome-133`.
- **Renovación de sesión robusta:** `RefreshSession` ya no da por buena una renovación solo porque SAPI devuelva cookies; exige credenciales OAuth rotadas o `responsetime`, evitando bucles de 401 cuando el `access_token` ha expirado.
- **Alineación con el cliente oficial de Windows:** `Accept: */*` y parámetros de `/sapi/profile/changes` (`type=picture,video,audio,file,folder`, `responsetime=true`, `sortby=creationdate`, `sortorder=descending`, `locked=true`) en lugar de `origin=omh,dropbox`.
- **Validación en vivo (issue #26):** 274 peticiones en 30 s con 2 workers de metadatos y 4 descargas concurrentes: **274/274 OK, 0 HTTP 403, 0 HTTP 429, 0 errores 5xx**. Descargas completas simultáneas de 4 fragmentos de 8 MB: **32 MB en 1,49 s, 0 fallos**, con HTTP/2.0.
- **Compatibilidad HyperBackup:** se mantiene la emulación local de los marcadores efímeros de control (`Control/@reader`, `@writer`, `lock_*`, `*.cinfo`) para no generar churn de crear/borrar en SAPI; los datos e índices reales del backup se siguen subiendo y verificando con sus checksums.

## [v2.2.15] - 2026-11-10

### 🛡️ Restauración del Transporte TLS Estándar, Eliminación de Pausas Artificiales WAF y Mapeo MED-1020 (Issues #17, #23 y #26)

- **Causa Raíz de los Bloqueos WAF 403 en Descargas Concurrentes / Ráfagas (Issues #23 y #26):**
  - Mediante pruebas de estrés controladas en vivo (30 peticiones concurrentes combinando descargas `/sapi/download/file` en streaming y consultas `/sapi/media`), se demostró que la combinación introducida en `v2.2.12` (`MaxVersion: tls.VersionTLS12` + `ForceAttemptHTTP2: true`) provocaba un **100% de bloqueos `HTTP 403` en AWS CloudFront WAF Bot Control** en cuanto 2 streams HTTP/2 se solapaban sobre TLS 1.2 (por ejemplo, mientras un archivo seguía descargándose en `DownloadFileStreamRange` tras liberarse el semáforo de cabeceras).
  - Se restaura el transporte TLS estándar de Go (`TLS 1.3/1.2` automático como en `v2.2.8`) y se elimina toda la maquinaria de pausas globales artificiales de 26s (`wafCooldownUntil`) y *pacing* forzado que la app oficial no utiliza, manteniendo la concurrencia 1:1 (`SAPI_MAX_CONCURRENT = 1` y semáforos WebDAV a `1`). En la misma prueba de estrés en vivo de 30 peticiones rápidas, el transporte restaurado obtuvo **30/30 (`100% HTTP 200 OK`) y 0 bloqueos WAF**.
- **Mapeo Explícito de `MED-1020` a `HTTP 413 Request Entity Too Large` y Documentación de Proxy Inverso (Issue #17):**
  - Se comprobó en vivo que el límite exacto por archivo en Telefónica SAPI es de `4 GiB` ($2^{32} = 4.294.967.296$ bytes), devolviendo el código interno `MED-1020` a partir de `4 GiB + 1 byte`. Si SAPI devuelve `MED-1020`, el proxy responde ahora directamente con `413 Request Entity Too Large` sin reintentar la subida desde disco.
  - Se documenta en `README.md` la configuración necesaria para **Nginx Proxy Manager (NPM) / Nginx** (`client_max_body_size 0;` y `proxy_request_buffering off;`) y el límite de 2 GiB de clientes Linux basados en `GVFS` (`gvfsd-dav`).

## [v2.2.14] - 2026-11-10

### 🛡️ Alineación 1:1 de Concurrencia con el Cliente Oficial de Escritorio de Windows (Issues #23 y #26)

- **Serialización Completa de Transferencias y Peticiones SAPI (Concurrencia = 1):**
  - Tras la investigación exhaustiva por ingeniería inversa sobre el binario nativo del cliente oficial (`Movistar Cloud-sync.exe` / Funambol Sync Engine), se demostró que el cliente oficial transfiere archivos y consulta metadatos en **serie estricta** (un único archivo a la vez mediante `Sync::ParallelPropagation::uploadFiles` / `downloadFiles` bloqueante).
  - Se eliminan los desajustes entre la capa WebDAV local y la capa SAPI:
    - Semáforos WebDAV alineados: `uploadSem = 1`, `downloadSem = 1`, `globalTransferSem = 1`, `uploadBufferSem = 1`.
    - Semáforo SAPI por defecto alineado: `SAPI_MAX_CONCURRENT = 1`.
  - Esto evita encolamientos invisibles, cancela el consumo inútil de buffers RAM para transferencias en espera y asegura un flujo idéntico al del cliente oficial de Windows, impidiendo que AWS CloudFront WAF detecte ráfagas anómalas.

## [v2.2.13] - 2026-11-10

### 🛡️ Caché en RAM de Descargas de Micro-Archivos (Backrest / restic), Pacing Conservador y Silencio Total en Pausa Manual (Issue #23)

- **Caché en Memoria para Descargas de Archivos Pequeños (`<= 256 KB`):**
  - Clientes como **Backrest / restic** y **Synology HyperBackup** descargan repetidamente los mismos archivos pequeños de configuración y claves (`config`, `keys/*`, `locks/*`, `_Syno_TaskConfig`, `version_info`) varias veces en pocos segundos durante las fases de verificación y desbloqueo de repositorio, disparando la regla por endpoint de `/sapi/download/file` en AWS CloudFront WAF.
  - Ahora, cuando `WebDAVFileReader` descarga íntegramente un archivo pequeño (`<= 256 KB`), almacena automáticamente su contenido en la caché en memoria (`uploadCache`), sirviendo las siguientes lecturas `GET` desde RAM en `0 ms` sin realizar llamadas adicionales a `/sapi/download/file` (con invalidación automática inmediata ante cualquier `PUT`, `DELETE` o `MOVE`).
- **Ajuste de Pacing y Concurrencia por Defecto contra Reglas de Tasa WAF:**
  - Se incrementa el espaciado por defecto entre peticiones SAPI (`SAPI_PACING_MS`) de `50 ms` a `150 ms` (~6,5 req/s máx.) y se reduce la concurrencia por defecto (`SAPI_MAX_CONCURRENT`) de `3` a `2`, manteniendo las ráfagas de exploración inicial de directorios (`PROPFIND`) siempre por debajo del umbral de CloudFront.
- **Silencio Absoluto durante la Pausa Manual del Usuario (`/stop`):**
  - Cuando el usuario pausa manualmente el proxy desde el Panel de Control Web, tanto el worker `KeepAlive` en segundo plano como el endpoint `/storage_info` de la WebUI omiten cualquier petición saliente hacia Movistar/O2 Cloud hasta que el usuario pulse explícitamente **Reanudar** (`/start`).

## [v2.2.12] - 2026-11-10

### 🛡️ Solución Definitiva a Bloqueos AWS CloudFront WAF por Huella TLS (JA3/JA4) y Optimización para HyperBackup (Issues #23 y #26)

- **Alineación de Huella TLS 1.2 + HTTP/2 con el Cliente Oficial de Windows (Causa Raíz de los 403 en el Arranque):**
  - Se identificó mediante análisis de tráfico que AWS CloudFront WAF Bot Control bloqueaba con `HTTP 403 (The request could not be satisfied)` el `ClientHello` híbrido TLS 1.3/1.2 por defecto de `crypto/tls` en Go (firma JA3/JA4 catalogada como cliente automatizado cuando se combina con `User-Agent: omh windows client 32.0.7.1`).
  - Se configura explícitamente `TLS 1.2` (`MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12`) junto con `ForceAttemptHTTP2: true` tanto en el transporte SAPI como en los clientes de login/renovación OAuth, igualando la negociación TLS del cliente oficial de escritorio de Windows y obteniendo respuestas `HTTP/2.0 200 OK` de forma inmediata y consistente desde el arranque.
- **Eliminación del Efecto Convoy (Estampida) y Pacing Global Mutex:**
  - Las peticiones que entran en pausa por enfriamiento WAF liberan ahora su slot de concurrencia (`sapiSem`) antes de dormir y lo re-adquieren de forma escalonada mediante un *pacer* global (`paceRequest`, configurable vía `SAPI_PACING_MS`, por defecto 50ms), impidiendo que múltiples goroutines despierten en el mismo milisegundo y re-disparen un bloqueo.
- **Renovación de TTL al Servir Caché Previa (*Stale-While-Error*) y Cero Consultas Redundantes:**
  - Cuando `getSubfolders`, `getMedia` o `GetStorageSpace` sirven datos de caché previa ante un error transitorio de red, se actualiza la marca temporal de la entrada en caché para evitar que cada segmento de ruta de HyperBackup vuelva a consultar SAPI repetidamente.
  - Ampliado el TTL de caché de directorios y medios a 120 segundos (manteniendo invalidación instantánea en memoria ante operaciones `PUT`, `MKCOL`, `DELETE` y `MOVE`).
  - El endpoint `/storage_info` del panel web comparte ahora la caché de cuota de `MovistarFS`, y `KeepAlive` omite sondeados si hay una ventana de enfriamiento WAF activa.

## [v2.2.11] - 2026-11-10

### 🛡️ Propagación de Errores de Listado (Issue #24) y Eliminación de Spam de Cuota (Issue #23)

- **Prevención de Falsos Listados Vacíos ante Errores de Red / WAF (Issue #24):**
  - Cuando SAPI falla al listar subcarpetas o archivos en una caché fría (sin datos previos en memoria), el proxy ya no devuelve un `HTTP 207 Multi-Status` con 0 elementos.
  - En su lugar, el error se propaga como `HTTP 500 Internal Server Error`, impidiendo que clientes de backup (Duplicati, restic, Synology HyperBackup, etc.) asuman erróneamente que los archivos remotos fueron eliminados (`MissingRemoteFiles`).
  - Añadido test de integración exhaustivo `TestPropfindDoesNotReturnEmptySuccessWhenProviderFails`.
  - Gracias a @Erdk2 por el análisis detallado y el caso de prueba reproducible en el Issue #24.

- **Deduplicación (*Singleflight*) y Caché Autónoma de Cuota (Issue #23):**
  - La consulta de espacio y cuota (`GetStorageSpace`) ahora utiliza *singleflight* y se almacena en caché durante 5 minutos, protegiendo SAPI de decenas de llamadas redundantes generadas por cada `PROPFIND` entrante al inyectar la cuota RFC 4331.
  - Si SAPI devuelve 403 o error de red, se reutiliza la cuota previa o un fallback de 5 minutos, evitando reintentar inmediatamente contra el WAF.
  - Se desacopla la cuota de la invalidación de archivos (`InvalidateCache` ya no descarta la cuota al crear o borrar ficheros).

## [v2.2.10] - 2026-11-09

### 🛡️ Solución Definitiva a Bloqueos AWS CloudFront WAF 403 (Issue #23)

- **Control de Concurrencia Saliente y Pacing hacia SAPI:**
  - Limitación estricta de peticiones concurrentes de metadatos salientes hacia Movistar/O2 Cloud SAPI (por defecto máx. 3 concurrentes, configurable vía `SAPI_MAX_CONCURRENT`) con espaciado (*pacing*) de 25-30ms para amortiguar ráfagas masivas de Synology HyperBackup, restic o backrest, evitando que el WAF de CloudFront interprete el tráfico como un ataque de denegación de servicio.
- **Circuit Breaker / Pausa Global de Seguridad (WAF Cooldown):**
  - Si CloudFront WAF activa un bloqueo HTTP 403, el proxy activa un silencio global de 30-40 segundos (`wafCooldownUntil`) deteniendo todas las peticiones salientes hacia SAPI.
  - Al no recibir ningún paquete durante la ventana, AWS WAF drena su contador de tasa (*rate-based rule*) y levanta el bloqueo de la IP automáticamente sin colapsar los reintentos.
- **Protección de Sesión en `KeepAlive` y `RefreshSession`:**
  - `KeepAlive` solo considera caducada la sesión si recibe un `HTTP 401 Unauthorized`. Los bloqueos 403 de CloudFront, 429 de tasa o errores transitorios ya no provocan falsos refrescos OAuth ni revocación accidental de credenciales.
  - `RefreshSession` preserva intactos los tokens en disco si el login SAPI es bloqueado por CloudFront WAF, impidiendo el bloqueo permanente del usuario.
- **Deduplicación en Vuelo (*Singleflight*) y Caché Resiliente en WebDAV:**
  - Deduplicación de peticiones concurrentes a la misma carpeta: si entran varias peticiones simultáneas para el mismo directorio, se ejecuta una única llamada a SAPI y las demás aguardan ese mismo resultado.
  - Fallback a caché previa (*serve stale*): si SAPI experimenta un bloqueo o rate limit temporal y la caché expiró recientemente, se sirve la información en memoria en lugar de fallar la petición WebDAV.
  - TTL de caché ampliado a 60 segundos por defecto.
- **Agradecimientos:**
  - A @jofera, @frjf y @uannight por los logs detallados y pruebas que permitieron diagnosticar la dinámica del bloqueo en el Issue #23.

## [v2.2.9] - 2026-11-09

### 🛡️ Resiliencia ante AWS CloudFront WAF y Validación de Creación de Carpetas

- **Resiliencia ante Bloqueos CloudFront WAF 403 (Issue #23):**
  - Se detectan e interceptan respuestas HTTP `403 Forbidden` generadas por el WAF de AWS CloudFront (`The request could not be satisfied`) ante ráfagas de peticiones de clientes de backup como Synology HyperBackup o restic.
  - Se aplica retroceso exponencial suave con jitter (hasta 5 reintentos con tope de 8s) en `DoRequest` y `UploadFileToFolder`, permitiendo que las ráfagas se procesen sin interrumpir las tareas de backup.
- **Validación Estricta de Errores en `CreateFolder` (Issue #21):**
  - Detección y parseo explícito de objetos de error en la respuesta de la API SAPI (como `FOL-1035: Maximum folder count reached for user`), impidiendo que el proxy devuelva éxito silencioso.
  - Validación de que el ID devuelto no sea `0`. Si SAPI no devuelve un ID válido o falla la creación, se propaga el error correspondiente al cliente WebDAV en lugar de crear carpetas fantasma con ID 0 que provocaban posteriores errores `MED-1030: Folder not found`.
- **Agradecimientos:**
  - A @basty68 por reportar detalladamente el comportamiento de `FOL-1035` en el Issue #21.
  - A @bytevictor por la investigación técnica y trazas de CloudFront WAF en el Issue #23.

## [v2.2.8] - 2026-11-07

### ⚡ Subida en Flujo Directo y Compatibilidad Windows WebClient
- **Subida en Flujo Concurrente (*Concurrent Spool + Stream*):**
  - Para subidas mayores a la cuota en RAM (`WEBDAV_BUFFER_MB`), el proxy ahora transmite concurrentemente los datos hacia Movistar/O2 Cloud SAPI conforme entran desde el cliente, guardando en paralelo una copia en `/tmp` por si hiciera falta reintentar.
  - Elimina los tiempos muertos de espera tras enviar el último byte (el archivo ya está transmitido a la nube en tiempo real), evitando que Windows WebClient cancele la petición con error por su timeout de 60 segundos (`SendReceiveTimeoutInSec`).
- **Soporte `PROPPATCH` sin truncado (`DeadPropsHolder`):**
  - Corrección de un fallo crítico donde la petición `PROPPATCH` enviada por Windows Explorer inmediatamente tras un `PUT` (para fijar atributos NTFS / Win32) abría el archivo con `os.O_RDWR` y truncaba el archivo recién subido a 0 bytes.
  - Los lectores y manejadores WebDAV implementan ahora `DeadPropsHolder`, respondiendo `200 OK` a las propiedades Win32 sin abrir escritores ni sobrescribir archivos en la nube.
- **Liberación de Bloqueos Huérfanos (`resilientLockSystem`):**
  - Implementación de un sistema de bloqueos resiliente que rastrea tokens y rutas para liberar automáticamente bloqueos WebDAV (`LOCK`) colgados cuando una subida se corta o se envía un `DELETE` incondicional, impidiendo errores de tipo `webdav: locked` o "el proceso no tiene acceso al archivo porque está bloqueado".
- **Documentación de Registro de Windows:**
  - Se añade `SendReceiveTimeoutInSec = 3600` a las recomendaciones oficiales de configuración de Windows WebClient en `README.md` y `docs/network-drive.md`.

## [v2.2.7] - 2026-11-06

### 🪟 Documentación y Solución Definitiva de Montaje en Windows (Issue #18)
- **Resolución del problema de reconexión persistente en Windows WebClient:**
  - Diagnóstico exhaustivo del comportamiento por diseño de Microsoft ([KB 2673544](https://learn.microsoft.com/en-US/troubleshoot/windows-client/networking/cannot-automatically-reconnect-dav-share)), por el cual el cliente nativo de Windows envía contraseñas vacías al reconectar tras reiniciar, provocando bucles de autenticación y bloqueos por límite de tasa (HTTP 429).
  - Guía oficial paso a paso y script PowerShell para montaje silencioso al inicio de sesión con clave protegida mediante Windows DPAPI (`ConvertTo-SecureString`) y parámetro `/persistent:no`.
  - Opciones de despliegue mediante Tarea Programada (`schtasks`) o carpeta de Inicio (`shell:startup`) sin ventanas emergentes.
  - Actualización de `README.md`, `docs/network-drive.md` y actualización del cuadro de honor en `CONTRIBUTORS.md` en agradecimiento a @aarizaga90.

## [v2.2.6] - 2026-11-06

### 🛡️ Integridad de Datos y Robustez en Re-subidas (`moveByReupload`) (PR #20)
- **Confirmación estricta del destino antes de borrar el origen:**
  - En renombrados con cambio de extensión que requieren re-subida, el archivo original en Movistar/O2 Cloud ya no se elimina inmediatamente tras el acuse del POST de subida.
  - Se verifica que el archivo de destino exista en SAPI (`GetMediaByID`), tenga un ID nuevo válido y que su tamaño coincida exactamente con el original.
  - Para archivos transmitidos en flujo (no cacheados en memoria), se re-descarga el archivo subido calculando y comparando su hash SHA-256 contra el origen. Si no coincide o se agota el tiempo de espera, la operación aborta y el archivo de origen se conserva intacto.
- **Protección frente a lecturas con cuerpo vacío de SAPI (`getBodyGuard`):**
  - Si Movistar/O2 Cloud responde a peticiones `GET`/`HEAD` con código `200`/`206` y `Content-Length > 0` pero no entrega ningún byte (sucede ocasionalmente con archivos recién subidos que aún no han sido indexados por el backend), el proxy intercepta la respuesta y devuelve un error `503 Service Unavailable` completo con mensaje descriptivo, evitando que clientes WebDAV (Duplicati, Synology, GVFS, etc.) acepten archivos truncados de 0 bytes como válidos.
- **Bloqueo ordenado por ruta (`acquireFolderLock`):**
  - Serialización de operaciones `MOVE`, `PUT` y `DELETE` sobre el mismo fichero mediante ordenación lexicográfica de bloqueos para prevenir condiciones de carrera e interbloqueos (*deadlocks*).
- *Agradecimiento a @aarizaga90 por la implementación, pruebas y contribución en el PR #20.*

## [v2.2.5] - 2026-11-05

### 🔒 Seguridad: Corrección de Bypass de Autenticación en NTLMv2 (GHSA-fpxr-64gm-wxvf)
- **Ligar sesiones NTLM a la conexión TCP real (`net.Conn`):**
  - Se sustituye el indexado de sesiones autenticadas por `r.RemoteAddr` (par IP:puerto) por un identificador unívoco de conexión mediante `http.Server.ConnContext`.
  - Evita que clientes no autenticados puedan heredar la sesión NTLM de otro usuario cuando un proxy inverso (Nginx, Traefik, Caddy, etc.) agrupa y reutiliza conexiones TCP upstream.
- **Invalidación inmediata en cierre de conexión (`ConnState`):**
  - Implementación de `http.Server.ConnState` para llamar automáticamente a `InvalidateConn(id)` al pasar la conexión a `StateClosed` o `StateHijacked`.
- **Desactivación de herencia de sesión NTLM tras proxies de confianza (`RemoteIsTrustedProxy`):**
  - Ante peticiones provenientes de `TRUSTED_PROXIES`, la autenticación se exige de forma estricta por petición sin confiar en la autenticación por conexión TCP upstream.
- **Suite de tests exhaustiva:** Cobertura con 7 tests unitarios en `internal/webdav/ntlm_connreuse_test.go`.
- *Agradecimiento especial a @aarizaga90 por el reporte de seguridad responsable y la contribución del parche.*

## [v2.2.4] - 2026-11-05

### 🛡️ Permisos y Resiliencia en Almacenamiento Temporal (`WEBDAV_TMPDIR`)
- **Auto-asignación de permisos en `docker-entrypoint.sh`:**
  - Se añade inicialización automática para directorios temporales personalizados (`WEBDAV_TMPDIR`, ej. `/app/tmp` mapeado desde el host).
  - Al arrancar como root, el contenedor crea y asigna la propiedad a `app:app` (UID `10001`) con permisos `700`.
  - Si el volumen montado desde el host restringe permisos a nivel de sistema de ficheros e impide el acceso al usuario `app`, el contenedor conmuta de forma segura y transparente a ejecución root sin provocar errores `405 Method Not Allowed` / `permission denied` en runtime.
- **Telemetría y Diagnóstico de Archivos Temporales:**
  - En caso de fallo al crear el archivo temporal en disco previo a la subida a Movistar/O2 Cloud (`os.CreateTemp`), se emite un log explícito indicando la ruta y el motivo exacto (permisos o falta de espacio libre en disco).

## [v2.2.3] - 2026-11-05

### 🐧 Compatibilidad Linux Desktop & Reverse Proxies (Issue #15)
- **Desafío NTLM Adaptativo (`shouldOfferNTLM`):**
  - Se restringe el envío de la cabecera `WWW-Authenticate: NTLM` exclusivamente a clientes Windows nativos (`Microsoft-WebDAV-MiniRedir`, `davclnt`, `winhttp`) o clientes que inicien explícitamente un handshake NTLM.
  - Para clientes Linux desktop (GNOME Nautilus/GVFS, KDE Dolphin/KIO, rclone, curl) se envía únicamente `WWW-Authenticate: Basic realm="WebDAV"`.
  - Soluciona el error `Intento de acceso NTLM fallido` al acceder desde Linux a través de reverse proxies (Nginx Proxy Manager, Traefik, Caddy), donde libsoup priorizaba erróneamente NTLM sobre Basic Auth y el proxy no mantenía la afinidad de conexión requerida por NTLM.
  - Se añade la variable de entorno `WEBDAV_NTLM` (`auto` [por defecto], `true`/`always`, `false`/`disabled`) para forzar o desactivar la negociación NTLM si fuera necesario.

### 🛡️ Absorción en Memoria de Sondas Duplicati (Issue #13 / PR #14)
- **Soporte transparente para el botón "Test connection" de Duplicati:**
  - La API SAPI de Telefónica rechaza de forma estricta los archivos temporales con extensión `.tmp` con error `MED-1000: Unknown exception in media handling`.
  - Duplicati ejecuta obligatoriamente una sonda creando, leyendo y borrando el archivo `duplicati-access-privileges-test.tmp`.
  - Se incorpora `DuplicatiProbeStore`, un almacén volátil en memoria RAM (TTL 5 min, límite 10MB) que intercepta y responde a nivel WebDAV (`PUT` -> 201, `GET` -> 200, `PROPFIND` -> 207, `DELETE` -> 204, `LOCK`/`UNLOCK`) sin enviar solicitudes a los servidores de Movistar/O2.

### ⚡ Optimizaciones y Consistencia en Renombrado (`moveByReupload` / PR #12)
- **Re-subida directa desde memoria y confirmación de URL SAPI:**
  - Al cambiar de extensión un archivo recién subido presente en `uploadCache` (RAM) o con tamaño $\le$ 256 KB, se re-sube directamente sin necesidad de descargarlo por red.
  - Para archivos mayores recién subidos, se implementa `waitForDownloadURL` con sondeo activo para garantizar que SAPI ha publicado la URL de descarga antes de proceder al reemplazo.
  - El archivo resultante se registra inmediatamente en `uploadCache` con su nuevo ID de SAPI para lecturas inmediatas consistentes.
  - Verificación estricta de integridad de tamaño de descarga antes de eliminar el archivo origen.

## [v2.2.2] - 2026-11-05

### 🐛 Corrección: Descarga de Archivos JSON y Metadatos de Home Assistant (Issue #11)
- **Soporte transparente para descarga de archivos JSON / JS legítimos:**
  - Se corrigió el falso positivo en `DownloadFileStreamRange` (`internal/sapi/client.go`), donde cualquier respuesta HTTP 200 con `Content-Type: application/json` o `text/javascript` era rechazada incondicionalmente como error de la API SAPI.
  - Ahora se realiza una inspección no destructiva de los primeros bytes mediante `bufio.Reader.Peek()`: solo se descartan las respuestas que efectivamente contengan la estructura de error de SAPI (`{"error": {"code": ...}}`, `error_code`, `status: "error"`) o si el archivo solicitado es un binario (`.tar`, `.zip`, `.iso`, etc.) que no debería retornar JSON.
  - Si el archivo descargado es un JSON de usuario válido (como los metadatos `<backup_id>.metadata.json` generados por el agente de backups de Home Assistant), el flujo se transmite íntegramente al cliente sin cortes ni excepciones `ContentLengthError (received 0 of N bytes)`.
  - Cobertura de tests unitarios exhaustiva en `internal/sapi/download_json_test.go`.

## [v2.2.1] - 2026-11-05

### 🪟 Autenticación NTLMv2 y Reconexión Persistente en Windows
- **Soporte NTLMv2 en Paralelo con HTTP Basic Auth:**
  - Implementación del protocolo de autenticación NTLMv2 (`internal/config/ntlm.go`, `internal/webdav/server.go`) junto a HTTP Basic Auth.
  - Permite la reconexión automática, persistente y silenciosa de unidades de red mapeadas en Windows 10 y Windows 11 (`WebClient` / `DAV Mini-Redirector`) tras el reinicio del sistema, eliminando el fallo recurrente de reconexión sin interacción del usuario.
  - Las cabeceras `WWW-Authenticate: Basic realm="WebDAV"` y `WWW-Authenticate: NTLM` se emiten conjuntamente, manteniendo compatibilidad total y transparente con clientes que utilizan Basic Auth (Linux, macOS, Duplicati, rclone, Synology HyperBackup, Cyberduck, curl, etc.).
- **Telemetría Segura de Credenciales (`DescribeCredentialShape`):**
  - Diagnóstico detallado en logs ante intentos fallidos de autenticación (longitud de usuario, presencia de dominio Windows `\`, longitud de contraseña, espacios al inicio/final o caracteres no-ASCII), facilitando la detección de codificaciones o entradas erróneas sin exponer jamás contraseñas ni secretos en texto plano.

## [v2.2.0] - 2026-11-04

### 🚀 Rendimiento, Concurrencia y Caché
- **Arquitectura de Concurrencia Desacoplada (4/4 con Techo Global de 5):**
  - Sustitución del semáforo compartido rígido de 3 hilos por semáforos independientes para subidas (`uploadSem = 4`) y descargas (`downloadSem = 4`), protegidos por un techo conjunto de seguridad (`globalTransferSem = 5`).
  - Optimiza de forma nativa los 4 hilos paralelos de Duplicati y acelera restauraciones sin sobrepasar la cuota por token de la API de Telefónica.
- **Caché Zero-Allocation y Resolución de Rutas O(1):**
  - Índices en memoria indexados por nombre (`byExact` y `byLower`) en la caché de carpetas y multimedia, eliminando la duplicación masiva de slices (`make([]MediaItem, ...)` y `copy()`) en cada resolución de ruta WebDAV.
- **Reutilización de Conexiones HTTP y Resiliencia SAPI:**
  - Configurado `MaxIdleConnsPerHost = 20` (frente al valor por defecto de 2 de Go) eliminando la destrucción y re-negociación continua de sockets TLS hacia `micloud.movistar.es`.
  - Retroceso exponencial adaptativo con jitter ante respuestas HTTP 429 (Too Many Requests) o 503 en SAPI (hasta 3 reintentos antes de abortar).
- **Buffer de Subida PUT en RAM (32 MB):**
  - Añadida variable `WEBDAV_BUFFER_MB` (por defecto 32 MB), permitiendo que el 99% de bloques de Duplicati y restic se procesen directamente en memoria RAM sin generar escrituras temporales en disco.
- **Suite de Pruebas de Interoperabilidad con `emersion/go-webdav`:**
  - Verificación de cumplimiento estricto del estándar RFC 4918 mediante el cliente oficial de referencia `emersion/go-webdav v0.7.0`.

### 🪟 Autenticación Multiplataforma y Redes Docker
- **Normalización de Credenciales Windows:**
  - Limpieza automática de prefijos de dominio habituales en Windows WebClient (`DOMAIN\usuario` y `\usuario` $\rightarrow$ `usuario`) y recorte de espacios en blanco accidentales.
  - Preservación exacta de contraseñas complejas que incluyan caracteres de dos puntos (`:`) o espacios internos.
- **Desafío RFC 4918 y Descubrimiento WebClient:**
  - Respuestas HTTP `401 Unauthorized` con el encabezado estándar `WWW-Authenticate: Basic realm="WebDAV"`.
  - Tratamiento especial para la petición exploratoria inicial `OPTIONS /` sin credenciales (devolviendo `200 OK` con `MS-Author-Via: DAV` y `DAV: 1, 2`), permitiendo al Explorador de Windows identificar el servicio antes de solicitar credenciales en `PROPFIND /`.
- **Detección Segura de IP y Anti-Spoofing (`TRUSTED_PROXIES`):**
  - Prioriza la IP real del socket (`RemoteAddr`) y solo evalúa `X-Forwarded-For` o `X-Real-IP` cuando la conexión procede de un proxy inverso explícitamente configurado.
- **Exclusión de Subredes Docker contra Bloqueos 429 (`BRUTE_FORCE_EXCLUDED_IPS`):**
  - Exclusión automática de subredes puente de Docker (`172.16.0.0/12`) y loopback del limitador de fuerza bruta, evitando que un cliente con clave errónea bloquee la pasarela compartida de Docker para toda la red local. La autenticación Basic Auth se sigue exigiendo en todo momento.

### 🐛 Correcciones Críticas de Compatibilidad
- **Mover y Renombrar Audio, Vídeo e Imágenes (PR #8):**
  - Incorporada la operación adecuada de SAPI según el tipo de archivo (`upload/audio`, `upload/video`, `upload/picture` o `upload/file`), evitando que fotos y música fallen silenciosamente al renombrarse o moverse con errores `MED-1005`.
  - Detección de errores devueltos en el cuerpo JSON de SAPI con códigos HTTP 2xx y reintentos ante archivos en validación (`MED-1017`).
- **Renombrado con Cambio de Extensión (`moveByReupload` - Issue #9):**
  - Si la extensión de un archivo cambia al renombrarse (ej. `.tmp` $\rightarrow$ `.zip.aes` en Duplicati), el proxy realiza automáticamente una descarga y re-subida con el nuevo nombre antes de borrar el original, sorteando la limitación de SAPI que provocaba errores `MED-1050` o forzaba la extensión original.
- **Persistencia de Notificaciones Telegram en WebUI (Issue #10):**
  - Solucionado el fallo al guardar la configuración de Telegram que solicitaba un teléfono válido aunque la cuenta ya estuviera vinculada, haciendo fallback automático a la cuenta activa.

## [v2.1.2] - 2026-11-03

### 🐛 Correcciones y Mejoras de Compatibilidad
- **Lectura Inmediata en O2 Cloud (PR #2, Issue #5):**
  - Consulta a SAPI por ID (`media?action=get`) para entradas recién subidas cuya respuesta no incluía `url` de descarga, evitando el error `COM-1005 Unsupported operation` y descargas de 0 bytes en herramientas como `restic check` o `rclone check --download`.
- **Conservación de Timestamp Original con `X-OC-Mtime` (PR #3):**
  - Soporte completo para la cabecera estándar de facto `X-OC-Mtime` (segundos Unix) utilizada por `rclone` y clientes Nextcloud/ownCloud.
  - Envío de `modificationdate` a SAPI y respuesta `X-OC-Mtime: accepted`.
  - Separación en `MemoryFile` entre `ModTime` (fecha servida al cliente) y `CachedAt` (caducidad de la caché en memoria).
- **Protección contra Subidas Cortadas e Incompletas (Issue #4):**
  - Incorporado `uploadGuard` en el cuerpo de peticiones `PUT`. Si la conexión con el cliente WebDAV se interrumpe o la cantidad de bytes recibidos no coincide con el `Content-Length` anunciado, se limpia el temporal y se aborta la subida sin modificar ni corromper archivos existentes en la nube.
- **Corrección de Colisiones de Nombres Parecidos (Issue #4):**
  - Eliminada la heurística agresiva de expresiones regulares para sufijos ` (1)`, permitiendo que archivos como `foto.jpg` y `foto (1).jpg` se traten como archivos completamente independientes al buscar, listar (`Readdir`) y borrar.
- **Corrección en Borrado de Carpetas en la Nube (Issue #7):**
  - Añadido parámetro obligatorio `&id=<folder_id>` en la llamada SAPI `POST /media/folder?action=softdelete`. Anteriormente SAPI devolvía código interno `COM-1011: Missing required parameter` provocando que las carpetas eliminadas por WebDAV no se borraran realmente en la nube de Movistar/O2.
  - Validación explícita de errores devueltos por SAPI al borrar carpetas y archivos, evitando reportar éxito falso.
- **Deadlock de RWMutex en Listado de Directorios:**
  - Corregido auto-deadlock en `WebDAVDirReader.Readdir` que congelaba el servidor WebDAV al solicitar `getMedia()` mientras se retenía un `RLock`.
- **Compatibilidad con Windows WebClient:**
  - Soporte para nombres de usuario con prefijo de dominio (`PC\usuario` o `.\usuario`) al validar Basic Auth.
  - Prevención de error `http: read on closed response body` en peticiones rechazadas con `HTTP 401`.
- **Documentación y Docker:**
  - Actualizadas las instrucciones y ejemplos de `README.md` y `docker-compose.yml` para usar `:latest` por defecto.

## [v2.1.0] - 2026-11-02

### 🔒 Seguridad y Hardening
- **Autenticación HTTP Basic Real (`WEBDAV_USER` / `WEBDAV_PASSWORD` y `WEBUI_USER` / `WEBUI_PASSWORD`):**
  - Validación de credenciales en tiempo constante (`crypto/subtle` + SHA-256) tanto en el servidor WebDAV como en el Panel Web (excepto `/health`).
  - Modo de actualización retrocompatible: si el contenedor se actualiza sin variables de autenticación definidas, arranca mostrando un aviso `[WARNING]` en lugar de entrar en bucle de reinicio (salvo que se active `REQUIRE_AUTH=true`).
  - Rate-limiting en memoria contra ataques de fuerza bruta por IP (bloqueo `429 Too Many Requests` tras 10 intentos fallidos por minuto, compatible con IPv4 e IPv6 mediante `net.SplitHostPort`).
- **Protección del Panel Web (`internal/webui`):**
  - Restricción estricta a método `POST` (`405 Method Not Allowed`), validación `Content-Type: application/json`, comprobación de `Origin`/`Host` contra CSRF (`403 Forbidden`) y límite de cuerpo de 1 MB (`http.MaxBytesReader`) en todos los endpoints mutadores.
  - Cabeceras de seguridad HTTP (`Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`) y respuesta `404 Not Found` para rutas desconocidas fuera de `/`.
  - Eliminada la exposición en claro de `telegram_bot_token` en `/verify_phone` (ahora devuelve `telegram_configured` y `telegram_token_masked`).
- **Persistencia y Enmascarado de Credenciales (`internal/config`, `internal/logger`, `internal/notifier`):**
  - Validación de formato de `bot_token` y `chat_id` de Telegram, rechazo de caracteres de control/saltos de línea (`\n`, `\r`, `\x00`) y escapado seguro de comillas en los archivos `.env`.
  - Archivo único por cuenta (`account_<phone>.env`) con permisos `0600` sobre directorio `0700` y limpieza automática de `.env` duplicados legacy para proteger la rotación de tokens (RTR).
  - Cifrado en reposo opcional con AES-256-GCM mediante la variable de entorno `TOKENS_ENCRYPTION_KEY` (`enc:v1:...`), manteniendo retrocompatibilidad con archivos existentes en texto plano.
  - Enmascarado de números de teléfono, `device_id` y tokens en logs (`logger.Mask`), y sanitización de errores `*url.Error` en el cliente de Telegram y SAPI.
- **Flujo OAuth2 Endurecido (`internal/auth`, `internal/webui`):**
  - Validación en tiempo constante del parámetro `state` OAuth2 (cuando se proporciona la URL de redirección), caducidad de sesiones de login pendientes a los 10 minutos y límite de memoria acotado.
  - Validación estricta por expresión regular precompilada en `ExtractAuthCode` y comprobación de errores de `crypto/rand.Read`.

### 🚀 Robustez y Contenedor
- **Actualización a Go 1.24 y `golang.org/x/net`:** Migración desde Go 1.22 (EOL) a Go 1.24 (`golang:1.24-alpine3.21`) y actualización de `golang.org/x/net` para mitigar CVEs conocidos en HTTP/2.
- **Ejecución No-Root con Migración Transparente:** El contenedor se ejecuta bajo el usuario `app` (`UID 10001`). Incluye `docker-entrypoint.sh` con `su-exec` para ajustar automáticamente la propiedad del volumen `/app/tokens` al actualizar desde versiones anteriores que corrían como `root`.
- **Límites y Timeouts HTTP:**
  - Configuración de `ReadHeaderTimeout` e `IdleTimeout` en ambos servidores HTTP y `ReadTimeout`/`WriteTimeout` en el panel web.
  - Límite real de tamaño de subida configurable mediante `MAX_UPLOAD_MB` (por defecto `4096` MB) con respuesta `413 Request Entity Too Large` y soporte de `WEBDAV_TMPDIR`.
  - `HEALTHCHECK` integrado en el binario (`/app/movistar-proxy -healthcheck`) y apagado ordenado esperando a transferencias `PUT` en curso.
- **Tests y CI:** Suite completa de tests unitarios y de integración (`config`, `auth`, `webdav`, `webui`) y workflow de CI con `go test -race`, `go vet`, `govulncheck` y escaneo Trivy.
