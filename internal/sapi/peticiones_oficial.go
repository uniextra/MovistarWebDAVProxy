package sapi

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Detalles de las consultas del cliente oficial que comparten funciones con el modo
// web. Comprobados en el ejecutable de Movistar Cloud 32.1.3 para macOS. Todo va
// detrás de officialClient(): fuera de él las peticiones no cambian.

// jsonContentType: la app manda «application/json» a secas.
func (c *Client) jsonContentType() string {
	if c.officialClient() {
		return "application/json"
	}
	return "application/json;charset=UTF-8"
}

// mediaByIDsURL: la app consulta los archivos por ID sin «origin».
func (c *Client) mediaByIDsURL() string {
	if c.officialClient() {
		return fmt.Sprintf("%s/media?action=get", c.baseURL)
	}
	return fmt.Sprintf("%s/media?action=get&origin=omh,dropbox", c.baseURL)
}

// officialItemFields: los campos que la app pide por ID, los mismos para archivos y carpetas.
var officialItemFields = []string{"name", "url", "creationdate", "modificationdate", "size", "etag", "folderid"}

// foldersWithoutParent indica si alguna carpeta que no es la raíz llega sin parentid.
func foldersWithoutParent(folders []FolderItem) bool {
	for _, f := range folders {
		if f.ParentID == 0 && !f.Magic {
			return true
		}
	}
	return false
}

// officialMediaByIDsData: los mismos campos que la app, en su orden, y los ID como
// números. Si alguno no es numérico se mandan todos como texto, como hasta ahora.
func officialMediaByIDsData(ids []string) map[string]interface{} {
	data := map[string]interface{}{
		"ids":    ids,
		"fields": officialItemFields,
	}
	nums := make([]int64, 0, len(ids))
	for _, id := range ids {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return data
		}
		nums = append(nums, n)
	}
	data["ids"] = nums
	return data
}

// downloadRangeHeader: al reanudar, la app pide el rango cerrado hasta el último byte.
// Sin tamaño conocido se deja abierto.
func (c *Client) downloadRangeHeader(offset, size int64) string {
	if c.officialClient() && size > offset {
		return fmt.Sprintf("bytes=%d-%d", offset, size-1)
	}
	return fmt.Sprintf("bytes=%d-", offset)
}

// replaceQueryParam cambia el valor de un parámetro sin reordenar ni recodificar el
// resto (url.Values.Encode ordena alfabéticamente y convierte las comas en %2C). Si no
// está, lo añade al final.
func replaceQueryParam(rawQuery, name, value string) string {
	pair := name + "=" + url.QueryEscape(value)
	if rawQuery == "" {
		return pair
	}
	parts := strings.Split(rawQuery, "&")
	found := false
	for i, p := range parts {
		if key, _, _ := strings.Cut(p, "="); key == name {
			parts[i] = pair
			found = true
		}
	}
	if !found {
		parts = append(parts, pair)
	}
	return strings.Join(parts, "&")
}
