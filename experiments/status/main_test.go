package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPageRendersSample(t *testing.T) {
	srv := httptest.NewServer(handler("testdata/status.json"))
	defer srv.Close()
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	buf := make([]byte, 1<<16)
	for {
		n, err := res.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	for _, want := range []string{"dsouza-lab", "20261206.abc1234", "https://status.lab.dsouza.io", "1a2b3c4d5e6f", "failed to build", "down"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if res, _ := http.Get(srv.URL + "/healthz"); res.StatusCode != 200 {
		t.Errorf("healthz: %d", res.StatusCode)
	}
}

func TestPageWithoutFile(t *testing.T) {
	srv := httptest.NewServer(handler("testdata/missing.json"))
	defer srv.Close()
	res, err := http.Get(srv.URL + "/")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("%v %v", res, err)
	}
}
