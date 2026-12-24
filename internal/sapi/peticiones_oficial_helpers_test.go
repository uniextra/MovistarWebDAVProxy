package sapi

import "testing"

func TestDownloadRangeHeaderSinTamano(t *testing.T) {
	t.Setenv("SAPI_CLIENT_PROFILE", "desktop")
	c := &Client{}
	for _, size := range []int64{0, 5, 10} {
		if got := c.downloadRangeHeader(10, size); got != "bytes=10-" {
			t.Errorf("tamaño %d: %s, se esperaba el rango abierto", size, got)
		}
	}
}

func TestReplaceQueryParam(t *testing.T) {
	for _, c := range [][2]string{
		{"", "k=a%2Bb"},
		{"x=1,2", "x=1,2&k=a%2Bb"},
		{"k=v&x=1,2", "k=a%2Bb&x=1,2"},
		{"xk=v&k=v", "xk=v&k=a%2Bb"},
	} {
		if got := replaceQueryParam(c[0], "k", "a+b"); got != c[1] {
			t.Errorf("%q → %q, se esperaba %q", c[0], got, c[1])
		}
	}
}

func TestOfficialMediaByIDsDataIDNoNumerico(t *testing.T) {
	ids, ok := officialMediaByIDsData([]string{"5", "abc"})["ids"].([]string)
	if !ok || len(ids) != 2 {
		t.Fatalf("ids = %v, se esperaban los originales", ids)
	}
}
