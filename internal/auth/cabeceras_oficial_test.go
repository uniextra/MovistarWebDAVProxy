package auth

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type memConn struct {
	net.Conn
	out bytes.Buffer
}

func (m *memConn) Write(p []byte) (int, error) { return m.out.Write(p) }

// Cabeceras en minúsculas y ordenadas, y detrás las de Qt; cuerpos intactos aunque las
// escrituras lleguen partidas por cualquier sitio y con varias peticiones seguidas.
func TestOfficialHeaderConn(t *testing.T) {
	in := "POST /sapi/media?action=get HTTP/1.1\r\nHost: h\r\nUser-Agent: ua\r\nContent-Length: 9\r\nAccept: */*\r\n" +
		"Accept-Encoding: gzip, deflate\r\nAccept-Language: es-ES,en,*\r\nConnection: Keep-Alive\r\nX-Deviceid: fol-a\r\nCookie: J=1\r\n\r\n" +
		"a\r\n\r\nB: c" +
		"GET /x HTTP/1.1\r\nHost: h\r\nX-Request-Id: 1\r\n\r\n"
	want := "POST /sapi/media?action=get HTTP/1.1\r\naccept: */*\r\ncontent-length: 9\r\ncookie: J=1\r\nuser-agent: ua\r\nx-deviceid: fol-a\r\n" +
		"Connection: Keep-Alive\r\nAccept-Encoding: gzip, deflate\r\nAccept-Language: es-ES,en,*\r\nHost: h\r\n\r\n" +
		"a\r\n\r\nB: c" +
		"GET /x HTTP/1.1\r\nx-request-id: 1\r\nHost: h\r\n\r\n"
	for _, size := range []int{1, 3, 7, 50, len(in)} {
		m := &memConn{}
		c := &officialHeaderConn{Conn: m}
		for rest := in; rest != ""; {
			n := min(size, len(rest))
			if w, err := c.Write([]byte(rest[:n])); err != nil || w != n {
				t.Fatalf("Write = %d, %v", w, err)
			}
			rest = rest[n:]
		}
		if m.out.String() != want {
			t.Fatalf("trozos de %d:\n%q\nse esperaba\n%q", size, m.out.String(), want)
		}
	}
	// Sin longitud conocida, el cuerpo pasa tal cual.
	m := &memConn{}
	chunked := "PUT /u HTTP/1.1\r\nHost: h\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n0\r\n\r\n"
	if _, err := (&officialHeaderConn{Conn: m}).Write([]byte(chunked)); err != nil || !strings.HasSuffix(m.out.String(), "Host: h\r\n\r\n3\r\nabc\r\n0\r\n\r\n") {
		t.Fatalf("chunked: %v %q", err, m.out.String())
	}
}

// Una longitud que no vale (negativa o que no es un número) no debe tirar el programa:
// el cuerpo pasa tal cual.
func TestOfficialHeaderConnLongitudInvalida(t *testing.T) {
	for _, l := range []string{"-1", "-9223372036854775808", "abc", "99999999999999999999"} {
		m := &memConn{}
		in := "POST /u HTTP/1.1\r\nHost: h\r\nContent-Length: " + l + "\r\n\r\ncuerpo"
		if n, err := (&officialHeaderConn{Conn: m}).Write([]byte(in)); err != nil || n != len(in) {
			t.Fatalf("%s: Write = %d, %v", l, n, err)
		}
		if !strings.HasSuffix(m.out.String(), "\r\n\r\ncuerpo") {
			t.Errorf("%s: %q", l, m.out.String())
		}
	}
}

func TestOfficialEncoding(t *testing.T) {
	const text = "contenido de prueba"
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Accept-Encoding")
		var z io.WriteCloser
		switch r.URL.Path {
		case "/gzip":
			w.Header().Set("Content-Encoding", "gzip")
			z = gzip.NewWriter(w)
		case "/zlib":
			w.Header().Set("Content-Encoding", "deflate")
			z = zlib.NewWriter(w)
		case "/raw":
			w.Header().Set("Content-Encoding", "deflate")
			z, _ = flate.NewWriter(w, 5)
		default:
			_, _ = io.WriteString(w, text)
			return
		}
		_, _ = io.WriteString(z, text)
		_ = z.Close()
	}))
	defer srv.Close()
	get := func(path, rng string) string {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		resp, err := (&http.Client{Transport: NewFingerprintedTransport()}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if len(req.Header.Values("Accept-Encoding")) != 0 {
			t.Error("no debe modificar la petición original")
		}
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return string(b)
	}
	for _, p := range []string{"/gzip", "/zlib", "/raw", "/plano"} {
		if s := get(p, ""); s != text || got != "gzip, deflate" {
			t.Errorf("%s: %q con Accept-Encoding %q", p, s, got)
		}
	}
	if get("/plano", "bytes=0-"); got != "" {
		t.Errorf("con Range no se anuncia compresión: %q", got)
	}
	t.Setenv("SAPI_OFFICIAL_CLIENT", "false")
	if get("/plano", ""); got != "gzip" {
		t.Errorf("sin cliente oficial debe quedar el de Go: %q", got)
	}
}

func TestExchangeCodeComoLaApp(t *testing.T) {
	var body, basic string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, basic = string(b), r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"access_token":"a","refresh_token":"r","expires_in":3600}`)
	}))
	defer srv.Close()
	t.Setenv("OAUTH_TOKEN_URL", srv.URL)
	if _, err := ExchangeCodeForTokens("c1", "v1", "movistar"); err != nil {
		t.Fatal(err)
	}
	if basic != "" || !strings.HasPrefix(body, "grant_type=authorization_code&code=c1&redirect_uri=") || !strings.HasSuffix(body, "&code_verifier=v1") {
		t.Errorf("movistar: auth=%v cuerpo=%.60q", basic != "", body)
	}
	_, _ = ExchangeCodeForTokens("c1", "v1", "o2")
	if basic == "" || !strings.Contains(body, "client_secret=") {
		t.Error("o2 no debe cambiar")
	}
	t.Setenv("SAPI_CLIENT_PROFILE", "browser")
	if _, _ = ExchangeCodeForTokens("c1", "v1", "movistar"); basic == "" {
		t.Error("el perfil browser no debe cambiar")
	}
}
