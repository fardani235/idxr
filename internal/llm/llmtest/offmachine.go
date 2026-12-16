package llmtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// OffMachine lets a test reach a fake service under a host name that is not
// this machine's, the way a real API endpoint is reached: over TLS with a
// verified certificate, at an address that is not a loopback one. The tool
// treats such an endpoint as off the machine, which a fake service at
// 127.0.0.1 never is, so this is how the rules for data that leaves the
// machine are exercised end to end.
//
// Nothing in the tool is changed or switched off for it. It uses what the
// tool already honours: the proxy of the environment, and the certificate
// directories of the environment. A proxy on a loopback port accepts the
// CONNECT for a name under idxr.test, a domain that never resolves, and
// joins it to a TLS endpoint on another loopback port; that endpoint holds a
// certificate for the name, signed by an authority made for the run, and
// answers each request with the handler of the fake service the test named.
//
// The environment is read once by the HTTP client and once by the
// certificate pool, so it is set before the first request of the process:
// in TestMain for commands run in the test process, and in the environment
// of a process the test starts.
type OffMachine struct {
	proxy net.Listener
	tls   net.Listener
	dir   string

	mu     sync.Mutex
	routes map[string]http.Handler // host -> the fake service
	seq    int
}

// offDomain is the domain of the names. The .test names never resolve, so a
// request that did not go through the proxy cannot reach anything.
const offDomain = "idxr.test"

// StartOffMachine starts the proxy and the TLS endpoint. Close stops them.
func StartOffMachine() (*OffMachine, error) {
	o := &OffMachine{routes: map[string]http.Handler{}}
	dir, err := os.MkdirTemp("", "idxr-offmachine-")
	if err != nil {
		return nil, err
	}
	o.dir = dir
	cert, err := o.certificates()
	if err != nil {
		o.Close()
		return nil, err
	}
	if o.tls, err = tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}); err != nil {
		o.Close()
		return nil, err
	}
	if o.proxy, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		o.Close()
		return nil, err
	}
	go http.Serve(o.tls, http.HandlerFunc(o.forward))
	go http.Serve(o.proxy, http.HandlerFunc(o.connect))
	return o, nil
}

// certificates makes the authority of the run and a certificate for every
// name under the domain, and writes the authority where the certificate pool
// of a process can be pointed.
func (o *OffMachine) certificates() (tls.Certificate, error) {
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "idxr test authority"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "*." + offDomain},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		DNSNames: []string{"*." + offDomain}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	if err := os.WriteFile(filepath.Join(o.dir, "authority.pem"), authority, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: key}, nil
}

// Environ is the environment that sends a process's requests for the names
// through the proxy and makes it trust the authority of the run, as
// NAME=value pairs. The certificates the machine already trusts stay
// trusted. A variable that would exempt the names from the proxy is emptied.
func (o *OffMachine) Environ() []string {
	proxy := "http://" + o.proxy.Addr().String()
	return []string{
		"HTTPS_PROXY=" + proxy, "https_proxy=" + proxy,
		"NO_PROXY=", "no_proxy=",
		"SSL_CERT_DIR=" + o.dir,
	}
}

// Setenv sets Environ in this process. It is for TestMain: the HTTP client
// and the certificate pool each read the environment once.
func (o *OffMachine) Setenv() error {
	for _, kv := range o.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}
	return nil
}

// Endpoint gives a fake service a name that is not on this machine and
// returns its address under that name, without a path:
// "https://e1.idxr.test". Each call makes a new name, so two tests never
// share one. The service is its handler: the requests for the name are
// answered by it directly, and it records them as it does its own.
func (o *OffMachine) Endpoint(service http.Handler) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seq++
	host := fmt.Sprintf("e%d.%s", o.seq, offDomain)
	o.routes[host] = service
	return "https://" + host
}

// connect is the proxy: it joins a CONNECT for a name of the domain to the
// TLS endpoint and refuses every other request, so nothing a test sends can
// leave the machine through it.
func (o *OffMachine) connect(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if r.Method != http.MethodConnect || err != nil || !strings.HasSuffix(host, "."+offDomain) {
		http.Error(w, "llmtest: this proxy only reaches names under "+offDomain, http.StatusForbidden)
		return
	}
	up, err := net.Dial("tcp", o.tls.Addr().String())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "llmtest: the connection cannot be taken over", http.StatusInternalServerError)
		return
	}
	down, _, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		up.Close()
		down.Close()
		return
	}
	go func() { io.Copy(up, down); up.Close() }()
	go func() { io.Copy(down, up); down.Close() }()
}

// forward is the TLS endpoint: it answers a request with the fake service
// its host name was given to.
func (o *OffMachine) forward(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	o.mu.Lock()
	service := o.routes[host]
	o.mu.Unlock()
	if service == nil {
		http.Error(w, "llmtest: no service has the name "+host, http.StatusBadGateway)
		return
	}
	service.ServeHTTP(w, r)
}

// Close stops the proxy and the endpoint and removes the authority. It is
// safe on a nil value.
func (o *OffMachine) Close() {
	if o == nil {
		return
	}
	if o.proxy != nil {
		o.proxy.Close()
	}
	if o.tls != nil {
		o.tls.Close()
	}
	if o.dir != "" {
		os.RemoveAll(o.dir)
	}
}
