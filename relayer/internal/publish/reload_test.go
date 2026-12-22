package publish

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// selfSigned writes a certificate of serial and its key.
func selfSigned(t *testing.T, serial int64, certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"localhost"}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	must(t, err)
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	must(t, err)
	must(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	must(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}), 0o600))
}

// A renewed certificate is served without a restart.
func TestServeReloadsTheCertificate(t *testing.T) {
	p := newPub(t)
	c := serveCfg(t, p)
	c.Publish.TLSCert = filepath.Join(t.TempDir(), "cert.pem")
	selfSigned(t, 1, c.Publish.TLSCert, c.Publish.TLSKey)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	c.Publish.Listen = l.Addr().String()
	l.Close()
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- p.Serve(cctx, c) }()
	defer func() { cancel(); must(t, <-done) }()
	serial := func() int64 {
		var conn *tls.Conn
		for i := 0; i < 100; i++ {
			if conn, err = tls.Dial("tcp", c.Publish.Listen, &tls.Config{InsecureSkipVerify: true}); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		must(t, err)
		defer conn.Close()
		return conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64()
	}
	if got := serial(); got != 1 {
		t.Fatal(got)
	}
	selfSigned(t, 2, c.Publish.TLSCert, c.Publish.TLSKey)
	later := time.Now().Add(time.Minute)
	must(t, os.Chtimes(c.Publish.TLSCert, later, later))
	if got := serial(); got != 2 {
		t.Fatalf("still the certificate of serial %d", got)
	}
}
