package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func newNativeTaskOrigin(t *testing.T, listener net.Listener, handler http.Handler) *httptest.Server {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	nativeOK(t, err)
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"danbooru.donmai.us", "cdn.donmai.us"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	nativeOK(t, err)
	target := httptest.NewUnstartedServer(handler)
	if listener != nil {
		nativeOK(t, target.Listener.Close())
		target.Listener = listener
	}
	target.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	target.StartTLS()
	t.Cleanup(target.Close)
	return target
}

func nativeTaskCA(t *testing.T, root string, target *httptest.Server) string {
	t.Helper()
	ca := filepath.Join(root, "fixture-ca.pem")
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: target.Certificate().Raw})
	nativeOK(t, os.WriteFile(ca, certificate, 0600))
	return ca
}

// Redirect only the child backend's resolution; neither test mode can send
// fixture requests to the real sites or needs host-wide DNS changes.
func nativeTaskDNS(t *testing.T) string {
	t.Helper()
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	nativeOK(t, err)
	t.Cleanup(func() { server.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, client, err := server.ReadFrom(buf)
			if err != nil {
				return
			}
			var req dnsmessage.Message
			if err := req.Unpack(buf[:n]); err != nil || len(req.Questions) != 1 {
				continue
			}
			q := req.Questions[0]
			resp := dnsmessage.Message{Header: dnsmessage.Header{ID: req.ID, Response: true, RecursionAvailable: true}, Questions: req.Questions}
			switch q.Name.String() {
			case "danbooru.donmai.us.", "cdn.donmai.us.":
				if q.Type == dnsmessage.TypeA {
					resp.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class}, Body: &dnsmessage.AResource{A: [4]byte{127, 0, 0, 2}}}}
				}
			default:
				resp.RCode = dnsmessage.RCodeNameError
			}
			packet, err := resp.Pack()
			if err == nil {
				_, _ = server.WriteTo(packet, client)
			}
		}
	}()
	return server.LocalAddr().String()
}

func useNativeTaskDNS(address string) {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}
}

func nativeProxyFixture(t *testing.T, target *httptest.Server) (map[string]any, *atomic.Int32) {
	t.Helper()
	hits := &atomic.Int32{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || (r.Host != "danbooru.donmai.us:443" && r.Host != "cdn.donmai.us:443") {
			http.Error(w, "unexpected target", 400)
			return
		}
		if r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("fixture:private-proxy-password")) {
			http.Error(w, "proxy credentials missing", 407)
			return
		}
		peer, err := net.DialTimeout("tcp", target.Listener.Addr().String(), time.Second)
		if err != nil {
			http.Error(w, "target unavailable", 502)
			return
		}
		defer peer.Close()
		conn, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		_ = peer.SetDeadline(time.Now().Add(15 * time.Second))
		_, _ = buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		if err := buffer.Flush(); err != nil {
			return
		}
		hits.Add(1)
		done := make(chan struct{})
		go func() { _, _ = io.Copy(peer, buffer); peer.Close(); close(done) }()
		_, _ = io.Copy(conn, peer)
		conn.Close()
		<-done
	}))
	t.Cleanup(upstream.Close)
	endpoint, err := url.Parse(upstream.URL)
	nativeOK(t, err)
	endpoint.User = url.UserPassword("fixture", "private-proxy-password")
	return map[string]any{"enabled": true, "auto_start": true, "transport_core_enabled": false, "inline_nodes": []string{endpoint.String()}, "probe_url": "https://danbooru.donmai.us/probe", "probe_timeout_seconds": 2}, hits
}
