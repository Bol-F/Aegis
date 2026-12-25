package main

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// The check of the image must work with TLS and must not accept the answer of
// anyone else.
func TestHealthcheck(t *testing.T) {
	dir := t.TempDir()
	ca, signer := keyPair(t, dir, "ca", nil, nil, 0)
	keyPair(t, dir, "console", ca, signer, x509.ExtKeyUsageServerAuth)
	keyPair(t, dir, "stranger", nil, nil, 0)
	file := func(name string) string { return filepath.Join(dir, name) }
	ready := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Host != "127.0.0.1:8081":
			w.WriteHeader(http.StatusMisdirectedRequest)
		case r.URL.Path == "/moved":
			http.Redirect(w, r, "/readyz", http.StatusFound)
		case r.URL.Path != "/readyz":
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	plain := httptest.NewServer(ready)
	defer plain.Close()
	pair, err := tls.LoadX509KeyPair(file("console.crt"), file("console.key"))
	if err != nil {
		t.Fatal(err)
	}
	secure := httptest.NewUnstartedServer(ready)
	secure.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	secure.StartTLS()
	defer secure.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()

	for _, x := range []struct {
		name, want string
		args       []string
	}{
		{"plain", "", []string{"--url", plain.URL + "/readyz"}},
		{"TLS", "", []string{"--url", secure.URL + "/readyz", "--ca", file("ca.crt")}},
		{"unknown authority", "certificate", []string{"--url", secure.URL + "/readyz"}},
		{"another authority", "certificate", []string{"--url", secure.URL + "/readyz", "--ca", file("stranger.crt")}},
		{"another name", "certificate", []string{"--url", secure.URL + "/readyz", "--ca", file("ca.crt"), "--host", "console.example.test:8081"}},
		{"authority without TLS", "https", []string{"--url", plain.URL + "/readyz", "--ca", file("ca.crt")}},
		{"missing authority", "not readable", []string{"--url", secure.URL + "/readyz", "--ca", file("nothing.crt")}},
		{"another host", "not ready", []string{"--url", plain.URL + "/readyz", "--host", "127.0.0.1:9"}},
		{"not ready", "not ready", []string{"--url", plain.URL + "/livez"}},
		{"redirect", "not ready", []string{"--url", plain.URL + "/moved"}},
		{"nobody", "not ready", []string{"--url", "http://" + closed.Addr().String() + "/readyz"}},
	} {
		err := runHealthcheck(t.Context(), x.args)
		if (err == nil) != (x.want == "") || err != nil && !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", x.name, err)
		}
	}
}
