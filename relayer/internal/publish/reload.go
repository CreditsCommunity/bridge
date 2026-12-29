package publish

import (
	"crypto/tls"
	"os"
	"sync"
	"time"
)

// reloading is the server's certificate, read again when its file changes: a renewed one needs no restart.
type reloading struct {
	cert, key string

	mu   sync.Mutex
	at   time.Time
	pair *tls.Certificate
}

// get is the certificate now. While the new files cannot be read (a renewal writes two), the last one is served.
func (r *reloading) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	info, err := os.Stat(r.cert)
	if err == nil && r.pair != nil && info.ModTime().Equal(r.at) {
		return r.pair, nil
	}
	if err == nil {
		var pair tls.Certificate
		if pair, err = tls.LoadX509KeyPair(r.cert, r.key); err == nil {
			r.pair, r.at = &pair, info.ModTime()
		}
	}
	if r.pair != nil {
		return r.pair, nil
	}
	return nil, err
}
