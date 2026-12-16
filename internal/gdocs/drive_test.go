package gdocs

import (
	"net/http"
	"testing"
	"time"
)

// A PDF download raises both the request timeout and the default
// transport's response header timeout, without changing the JSON client.
func TestThePDFClientRaisesTheResponseHeaderTimeout(t *testing.T) {
	const timeout = 7 * time.Minute
	client := newClientWithTimeout(nil, timeout)
	if client.Timeout != timeout {
		t.Fatalf("the request timeout is %s", client.Timeout)
	}
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the transport is %T", client.Transport)
	}
	if tr.ResponseHeaderTimeout != timeout {
		t.Fatalf("the response header timeout is %s, want %s", tr.ResponseHeaderTimeout, timeout)
	}
	if tr.MaxResponseHeaderBytes != maxHeaderBytes {
		t.Fatalf("the response header limit is %d", tr.MaxResponseHeaderBytes)
	}

	ordinary := newClient(nil)
	if ordinary.Timeout != RequestTimeout {
		t.Fatalf("the JSON request timeout is %s", ordinary.Timeout)
	}
	ordinaryTransport, ok := ordinary.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the JSON transport is %T", ordinary.Transport)
	}
	if ordinaryTransport.ResponseHeaderTimeout != RequestTimeout {
		t.Fatalf("the JSON response header timeout is %s", ordinaryTransport.ResponseHeaderTimeout)
	}
	if client.Transport == ordinary.Transport {
		t.Fatal("the PDF and JSON clients share a transport with different header timeouts")
	}
}

// A custom transport is kept as it is.
func TestTheClientKeepsACustomTransport(t *testing.T) {
	custom := http.DefaultTransport
	client := newClientWithTimeout(custom, time.Minute)
	if client.Transport != custom || client.Timeout != time.Minute {
		t.Fatalf("transport %T timeout %s", client.Transport, client.Timeout)
	}
}
