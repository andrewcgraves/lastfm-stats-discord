package fakeworld

import (
	"bufio"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

// The hosts that exist in this world.
const (
	discordHost      = "discord.com"
	gatewayHost      = "gateway.discord.gg"
	listenBrainzHost = "api.listenbrainz.org"
	lastFMHost       = "ws.audioscrobbler.com"
)

// proxyHandler accepts CONNECT for the hosts of this world, terminates TLS as
// that host, and hands the connection to inside. It never dials out.
func (w *World) proxyHandler(inside *tunnels) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.violate("proxy", "%s %s was sent without TLS", r.Method, r.URL.Redacted())
			http.Error(rw, "only CONNECT is supported", http.StatusMethodNotAllowed)
			return
		}
		host, port, err := net.SplitHostPort(r.Host)
		if err != nil || port != "443" || !knownHost(host) {
			w.violate("proxy", "the bot tried to reach %s, which is not part of the world. If that is intended, teach internal/fakeworld about it", r.Host)
			http.Error(rw, "no such host in this world", http.StatusForbidden)
			return
		}
		conn, _, err := http.NewResponseController(rw).Hijack()
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := conn.SetDeadline(time.Time{}); err != nil {
			_ = conn.Close()
			return
		}
		if _, err := conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
			_ = conn.Close()
			return
		}
		inside.deliver(tls.Server(conn, &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return w.cfg.Authority.certificate(host) },
		}))
	})
}

func knownHost(host string) bool {
	switch host {
	case discordHost, gatewayHost, listenBrainzHost, lastFMHost:
		return true
	}
	return false
}

// siteHandler serves every host of the world and logs the traffic.
func (w *World) siteHandler() http.Handler {
	sites := map[string]http.Handler{
		discordHost:      w.discordHandler(),
		gatewayHost:      http.HandlerFunc(w.serveGateway),
		listenBrainzHost: w.listenBrainzHandler(),
		lastFMHost:       http.HandlerFunc(w.serveLastFM),
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		site, ok := sites[r.Host]
		if !ok {
			w.violate("proxy", "request for host %q inside a tunnel", r.Host)
			http.Error(rw, "no such host in this world", http.StatusMisdirectedRequest)
			return
		}
		seen := &statusRecorder{ResponseWriter: rw, status: http.StatusOK}
		site.ServeHTTP(seen, r)
		w.note(r.Host, r.Method+" "+r.URL.Path, seen.status)
	})
}

// statusRecorder remembers the status for the traffic log. A hijacked
// connection has status 0 unless the handler answered first.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Hijack lets the gateway upgrade to a websocket, and lets a fault drop the
// connection.
func (s *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	s.status = 0
	return http.NewResponseController(s.ResponseWriter).Hijack()
}

// tunnels is a net.Listener whose connections come from the proxy.
type tunnels struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

var errTunnelsClosed = errors.New("the world has stopped")

func newTunnels() *tunnels {
	return &tunnels{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (t *tunnels) deliver(c net.Conn) {
	select {
	case t.conns <- c:
	case <-t.done:
		_ = c.Close()
	}
}

func (t *tunnels) Accept() (net.Conn, error) {
	select {
	case c := <-t.conns:
		return c, nil
	case <-t.done:
		return nil, errTunnelsClosed
	}
}

func (t *tunnels) Close() error {
	t.once.Do(func() { close(t.done) })
	return nil
}

func (t *tunnels) Addr() net.Addr { return &net.TCPAddr{} }
