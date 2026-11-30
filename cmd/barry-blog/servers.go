package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"radio-tuba/internal/radio/audio"
	"radio-tuba/internal/site"
	"slices"
	"time"

	"github.com/caddyserver/certmagic"
)

// sendBuffer caps the kernel's send buffer for each connection: how much it
// will hold for a listener, sent but not yet acknowledged, before Write
// blocks. Only a blocked Write starts the radio stream's write deadline, so a
// stalled listener is noticed after about 4 + 15 seconds. Left alone, the
// kernel can grow the buffer to 4 MB, over four minutes of audio, all of it
// before the deadline even starts counting.
//
// Four seconds of audio is still four times what's in flight to a listener
// with a whole second's round trip, and it holds the 48 KB burst a new
// listener starts with.
const sendBuffer = 4 * audio.Bitrate / 8 // 64,000 bytes

// serve runs the public site and the voice server until ctx is cancelled,
// then shuts them down. It fails if PROD's sockets or certificate
// management can't be set up.
func serve(ctx context.Context, cfg config, public, voice http.Handler, logger *slog.Logger) error {

	// Every request's context comes from ctx, so at shutdown each open
	// /radio/now-playing sees r.Context().Done() and ends. (Streams end
	// anyway, when the broadcaster closes their mailboxes, but nothing
	// closes the board.) Otherwise Shutdown would wait its full 5 seconds
	// for them.

	siteConfig := site.Config{
		PostsDir: dir,
		BaseURL:  domains[0],
		Logger:   logger,
	}

	siteHandler, err := site.New(siteConfig, public)
	if err != nil {
		return err
	}

	siteServer := newServer(siteHandler, logger)
	siteServer.BaseContext = func(net.Listener) context.Context { return ctx }

	privateServer := newServer(voice, logger)
	// Only used in PROD: the plain-HTTP server on port 80.
	var redirectServer *http.Server

	switch cfg.platform {
	case "DEV":
		// Plain HTTP on 8080: no certificates, no redirect, just the site.
		siteServer.Addr = ":8080"
		go func() {
			logger.Info("server starting", "addr", siteServer.Addr)
			if err := siteServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				logger.Error("site server stopped", "error", err)
			}
		}()

	case "PROD":
		listenProd(ctx, cfg, siteServer, logger)
	default:
		return fmt.Errorf("PLATFORM must be DEV or PROD", nil)
	}

	privateServer.Addr = "127.0.0.1:8081"
	go func() {
		logger.Info("voice server starting", "addr", privateServer.Addr)
		if err := privateServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("private server stopped", "error", err)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := siteServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("site server forcefully shut down", "error", err)
	}
	if redirectServer != nil {
		if err := redirectServer.Shutdown(shutdownCtx); err != nil {
			logger.Error("redirect server forcefully shut down", "error", err)
		}
	}

	if err := privateServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("private server forcefully shut down", "error", err)
	}

	return nil
}

// listenProd starts PROD's public servers on systemd's sockets: the site
// over TLS on 443, and on 80 the ACME challenges plus redirectToHTTPS. It
// returns the port-80 server so serve can shut it down.
func listenProd(ctx context.Context, cfg config, siteServer *http.Server, logger *slog.Logger) (*http.Server, error) {
	// systemd (as root) has already opened ports 80 and 443 and passed them
	// to us, so this process never needs permission to bind them itself.
	httpListener, err := listenerFromFD(3, "http")
	if err != nil {
		return siteServer, fmt.Errorf("couldn't use port 80 socket from systemd: %d", err)
	}
	httpsListener, err := listenerFromFD(4, "https")
	if err != nil {
		return siteServer, fmt.Errorf("couldn't use port 443 socket from systemd", err)
	}

	certmagic.DefaultACME.Agreed = true // accepts Let's Encrypt's terms of service
	certmagic.DefaultACME.Email = cfg.acmeEmail

	// magic manages certificates (cache, storage, renewal); issuer obtains
	// them from Let's Encrypt over ACME.
	magic := certmagic.NewDefault()
	issuer := certmagic.NewACMEIssuer(magic, certmagic.DefaultACME)
	magic.Issuers = []certmagic.Issuer{issuer}

	redirectServer := newServer(issuer.HTTPChallengeHandler(redirectToHTTPS(cfg.domains)), logger)
	go func() {
		if err := redirectServer.Serve(httpListener); err != nil && err != http.ErrServerClosed {
			logger.Error("redirect server stopped", "error", err)
		}
	}()

	// Port 443 serves the site over TLS. magic.TLSConfig picks the right
	// certificate during each handshake and answers TLS-ALPN challenges.
	// It only advertises the "acme-tls/1" protocol, so browsers' "h2" and
	// "http/1.1" have to be added or their handshakes are refused. Listing
	// "h2" also enables HTTP/2.
	tlsConfig := magic.TLSConfig()
	tlsConfig.NextProtos = append(tlsConfig.NextProtos, "h2", "http/1.1")
	go func() {
		if err := siteServer.Serve(tls.NewListener(httpsListener, tlsConfig)); err != nil && err != http.ErrServerClosed {
			logger.Error("site server stopped", "error", err)
		}
	}()

	// Only now ask for certificates. certmagic can't bind 80/443 itself, so
	// it checks that something is already listening there and relies on
	// the two servers above to answer the challenges.
	if err := magic.ManageAsync(ctx, domains); err != nil {
		return siteServer, fmt.Errorf("couldn't start certificate management", err)
	}
	return siteServer, nil
}

// redirectToHTTPS sends every request to the same path over HTTPS: on the
// host it asked for if that's one of domains, otherwise on domains[0].
func redirectToHTTPS(domains []string) http.Handler {
	// Port 80 never serves the site. It answers Let's Encrypt's HTTP-01
	// challenges and redirects everything else to HTTPS.
	// The Host header is client-controlled, so only redirect to a domain we
	// actually serve; anything else goes to the main domain.

	redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := domains[0]
		if slices.Contains(domains, r.Host) {
			host = r.Host
		}
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusMovedPermanently)
	})
	return redirect
}

// shutdown gives every server 5 seconds, together, to finish. A nil one
// (DEV has no redirect server) is skipped.
func shutdown(logger *slog.Logger, servers ...*http.Server) {

}

// newServer returns an http.Server with timeouts set, so a client that sends
// its request slowly (a "slow loris") can't hold a connection open forever.
// WriteTimeout limits a whole response, which would cut every radio listener
// off after 15 seconds, so the stream handler moves its own deadline before
// each write. Every connection's send buffer is capped at sendBuffer.
func newServer(handler http.Handler, logger *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,

		// Called once for each new connection, before any request is read
		// from it, in the same loop that accepts connections, so it must be
		// quick (one system call is). It can't refuse a connection, only
		// report a problem: the connection still works, with the kernel's
		// own buffer size.
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if err := setSendBuffer(c, sendBuffer); err != nil {
				logger.Warn("couldn't limit the send buffer", "remote", c.RemoteAddr(), "error", err)
			}
			return ctx
		},
	}
}

// setSendBuffer sets the kernel's send buffer for c to size bytes. Setting it
// also stops the kernel growing it by itself, which is the point.
func setSendBuffer(c net.Conn, size int) error {
	// In PROD every connection arrives wrapped in TLS. The buffer belongs to
	// the TCP connection underneath, which NetConn returns.
	if tlsConn, ok := c.(*tls.Conn); ok {
		c = tlsConn.NetConn()
	}
	// net.Conn is an interface. A TCP connection is a *net.TCPConn
	// underneath, and only that has a send buffer to set.
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		return fmt.Errorf("not a TCP connection: %T", c)
	}
	return tcp.SetWriteBuffer(size)
}

// listenerFromFD turns a socket that systemd opened for us into a net.Listener.
// File descriptors 0-2 are stdin/stdout/stderr, so systemd's sockets start at 3,
// in the order of the ListenStream lines in barry-blog.socket.
func listenerFromFD(fd uintptr, name string) (net.Listener, error) {
	return net.FileListener(os.NewFile(fd, name))
}
