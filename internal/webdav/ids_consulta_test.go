package webdav

import (
	"encoding/json"
	"strings"
)

// idsConsulta son los ID de una consulta media?action=get: la web los manda como texto
// y la app (perfil desktop) como números.
type idsConsulta []string

func (ids *idsConsulta) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*ids = nil
	for _, r := range raw {
		*ids = append(*ids, strings.Trim(string(r), `"`))
	}
	return nil
}
