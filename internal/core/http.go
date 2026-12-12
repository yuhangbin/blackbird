package core

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Preserve bytes buffered during protocol detection and HTTP hijacking.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// Pass only HTTP connections to net/http. Classification is concurrent, so
// a client that hasn't sent its first byte cannot stall the listener.
type httpListener struct {
	ctx      context.Context
	addr     net.Addr
	incoming chan net.Conn
}

func (l *httpListener) Addr() net.Addr { return l.addr }
func (l *httpListener) Close() error   { return nil }
func (l *httpListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.incoming:
		return c, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

type webConn struct {
	net.Conn
	once sync.Once
	done chan struct{}
}

func (c *webConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.done) })
	return err
}
func (l *httpListener) serve(c net.Conn) {
	wc := &webConn{Conn: c, done: make(chan struct{})}
	select {
	case l.incoming <- wc:
		// Keep the session's cancellation hook alive, including after Hijack.
		<-wc.done
	case <-l.ctx.Done():
	}
}

func (s *ConnectionSession) startHTTP(ctx context.Context, addr net.Addr) *httpListener {
	l := &httpListener{ctx: ctx, addr: addr, incoming: make(chan net.Conn)}
	server := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: 12 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 128 << 10,
		ErrorLog: log.New(io.Discard, "", 0),
	}
	s.wg.Add(1)
	go func() { defer s.wg.Done(); _ = server.Serve(l) }()
	return l
}

func target(r *http.Request) (host, addr string, err error) {
	bad := errors.New("invalid proxy target")
	if r.ProtoMajor != 1 || r.URL.User != nil || r.URL.Fragment != "" {
		return "", "", bad
	}
	if r.Method == http.MethodConnect {
		if r.RequestURI != r.URL.Host || r.URL.Path != "" || r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
			return "", "", bad
		}
	} else if r.URL.Scheme != "http" || !r.URL.IsAbs() {
		return "", "", bad
	}
	host = r.URL.Hostname()
	if ip, e := netip.ParseAddr(host); e == nil {
		if ip.Zone() != "" {
			return "", "", bad
		}
		host = ip.Unmap().String()
	} else if !ValidDomain(strings.TrimSuffix(host, ".")) {
		return "", "", bad
	}
	port := r.URL.Port()
	if port == "" && r.Method != http.MethodConnect && !strings.HasSuffix(r.URL.Host, ":") {
		port = "80"
	}
	p, e := strconv.ParseUint(port, 10, 16)
	if e != nil || p == 0 {
		return "", "", bad
	}
	return host, net.JoinHostPort(host, strconv.Itoa(int(p))), nil
}

func (s *ConnectionSession) serveHTTP(w http.ResponseWriter, r *http.Request) {
	host, addr, err := target(r)
	if err != nil {
		http.Error(w, "Expected an absolute HTTP URL or CONNECT host:port", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodConnect {
		remote, err := s.open(r.Context(), r.RemoteAddr, "CONNECT", host, addr)
		if err != nil {
			http.Error(w, "Cannot establish tunnel", http.StatusBadGateway)
			return
		}
		defer remote.Close()
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Time{})
		if _, err = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		s.relay(&bufferedConn{Conn: c, reader: rw.Reader}, remote)
		return
	}
	// A client can change host on a persistent proxy connection. Make a new
	// routing decision for each request. The transport cannot use env proxies
	// or pool a connection selected under a previous rule set.
	tr := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: 90 * time.Second,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return s.open(r.Context(), r.RemoteAddr, "HTTP", host, addr)
		},
	}
	p := httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.Host = pr.Out.URL.Host
			pr.Out.Header.Del("Proxy-Authorization")
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "Upstream request failed", http.StatusBadGateway)
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	p.ServeHTTP(w, r)
}
