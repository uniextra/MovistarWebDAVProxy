package auth

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"movistar-webdav-proxy/internal/config"
)

// Orden y mayúsculas de las cabeceras del cliente oficial. La app guarda las suyas en
// un std::map (en minúsculas y por orden alfabético) y Qt añade detrás Connection,
// Accept-Encoding, Accept-Language y Host. net/http escribe Host primero y el resto con
// la inicial en mayúscula, así que se recolocan al salir, ya montadas.

// qtHeaders: las que pone Qt, en su orden.
var qtHeaders = []string{"Connection", "Accept-Encoding", "Accept-Language", "Host"}

const maxOfficialHeaderBytes = 1 << 20

// officialHeaderConn reescribe la cabecera de cada petición HTTP/1.1 que pasa por la
// conexión; los cuerpos salen intactos.
type officialHeaderConn struct {
	net.Conn
	head []byte // cabecera a medio recibir
	body int64  // bytes de cuerpo pendientes de la petición en curso
	raw  bool   // sin longitud conocida (chunked): el resto pasa tal cual
}

// dialOfficialHTTP1 es dialTLSContextHTTP1Only con las cabeceras como la app.
func dialOfficialHTTP1(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := dialTLSContextHTTP1Only(ctx, network, addr)
	if err != nil || !config.OfficialClient() {
		return conn, err
	}
	return &officialHeaderConn{Conn: conn}, nil
}

func (c *officialHeaderConn) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		if c.raw {
			if _, err := c.Conn.Write(p); err != nil {
				return 0, err
			}
			return total, nil
		}
		if c.body > 0 {
			n := int64(len(p))
			if n > c.body {
				n = c.body
			}
			if _, err := c.Conn.Write(p[:n]); err != nil {
				return 0, err
			}
			c.body -= n
			p = p[n:]
			continue
		}
		c.head = append(c.head, p...)
		end := bytes.Index(c.head, []byte("\r\n\r\n"))
		if end < 0 {
			if len(c.head) > maxOfficialHeaderBytes {
				p, c.head, c.raw = c.head, nil, true
				continue
			}
			return total, nil
		}
		head, rest := c.head[:end], c.head[end+4:]
		c.head = nil
		out, length, known := officialHeaderBlock(head)
		c.raw = !known
		n := len(rest)
		if known && int64(n) > length {
			n = int(length)
		}
		// Cabecera y primer trozo del cuerpo en la misma escritura, como llegaron.
		if _, err := c.Conn.Write(append(out, rest[:n]...)); err != nil {
			return 0, err
		}
		if known {
			c.body = length - int64(n)
		}
		p = rest[n:]
	}
	return total, nil
}

// officialHeaderBlock recoloca una cabecera sin su línea en blanco final. Devuelve la
// longitud del cuerpo y false si no se conoce.
func officialHeaderBlock(head []byte) (out []byte, length int64, known bool) {
	lines := strings.Split(string(head), "\r\n")
	known = true
	qt := make(map[string]string, len(qtHeaders))
	app := make([]string, 0, len(lines))
	for _, line := range lines[1:] {
		name, value, _ := strings.Cut(line, ":")
		lower := strings.ToLower(name)
		value = strings.TrimSpace(value)
		switch lower {
		case "content-length":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				n, known = 0, false
			}
			length = n
		case "transfer-encoding":
			known = false
		}
		isQt := false
		for _, h := range qtHeaders {
			if strings.EqualFold(h, name) {
				qt[h], isQt = value, true
			}
		}
		if !isQt {
			app = append(app, lower+": "+value)
		}
	}
	sort.SliceStable(app, func(i, j int) bool {
		a, _, _ := strings.Cut(app[i], ":")
		b, _, _ := strings.Cut(app[j], ":")
		return a < b
	})
	var b bytes.Buffer
	b.Grow(len(head) + 4)
	b.WriteString(lines[0] + "\r\n")
	for _, l := range app {
		b.WriteString(l + "\r\n")
	}
	for _, h := range qtHeaders {
		if v, ok := qt[h]; ok {
			b.WriteString(h + ": " + v + "\r\n")
		}
	}
	b.WriteString("\r\n")
	return b.Bytes(), length, known
}

// officialEncoding anuncia «gzip, deflate» como Qt. Como con el gzip automático de
// net/http, no se toca lo que ya trae la cabecera ni las peticiones con Range. Devuelve
// true si hay que descomprimir la respuesta.
func officialEncoding(req *http.Request) (*http.Request, bool) {
	if !config.OfficialClient() || req.Method == http.MethodHead ||
		req.Header.Get("Accept-Encoding") != "" || req.Header.Get("Range") != "" {
		return req, false
	}
	r := req.Clone(req.Context())
	r.Header.Set("Accept-Encoding", "gzip, deflate")
	return r, true
}

// decodeOfficialEncoding descomprime la respuesta a una petición de officialEncoding.
func decodeOfficialEncoding(resp *http.Response) {
	if resp == nil || resp.Body == nil || resp.Body == http.NoBody {
		return
	}
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if enc != "gzip" && enc != "deflate" {
		return
	}
	resp.Body = &decodedBody{src: resp.Body, enc: enc}
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Uncompressed = true
}

// decodedBody abre el descompresor en la primera lectura: una respuesta sin cuerpo no
// da error hasta que se lee.
type decodedBody struct {
	src io.ReadCloser
	enc string
	r   io.Reader
	err error
}

func (d *decodedBody) Read(p []byte) (int, error) {
	if d.r == nil && d.err == nil {
		br := bufio.NewReader(d.src)
		first, err := br.Peek(2)
		switch {
		case len(first) == 0:
			d.err = err // cuerpo vacío o corte
		case d.enc == "gzip":
			d.r, d.err = gzip.NewReader(br)
		case len(first) == 2 && first[0]&0x0f == 8 && (int(first[0])<<8|int(first[1]))%31 == 0:
			d.r, d.err = zlib.NewReader(br)
		default:
			d.r = flate.NewReader(br) // «deflate» sin cabecera zlib
		}
	}
	if d.err != nil {
		return 0, d.err
	}
	return d.r.Read(p)
}

func (d *decodedBody) Close() error { return d.src.Close() }
