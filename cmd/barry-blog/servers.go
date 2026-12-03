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

// buffer is needed here to cap the kernel's send buffer for each connection.
// Only a blocked write starts the radio stream's write deadline, so a stalled
// listener isn't noticed immediately. This cap limits how much the kernel will
// hold for a listener that has had data sent to it but not yet acknowledged
// chosen four seconds of audio to be a reasonable cap
const sendBufferSize = 4 * audio.Bitrate / 8 // 64,000 bytes

// Serve runs the public site and the voice server until ctx is cancelled,
// then shuts them down. It fails if PROD's sockets or certificate
// management can't be set up.
func serve(ctx context.Context, cfg config, radioHandler, voiceHandler http.Handler, logger *slog.Logger) error {

	// Every request's context comes from ctx, so at shutdown each open
	// /radio/now-playing sees r.Context().Done() and ends. (Streams end
	// anyway, when the broadcaster closes their channels, but nothing
	// closes the board.) Otherwise Shutdown would wait its full 5 seconds
	// for them.

	siteConfig := site.Config{
		PostsDir: cfg.postsDir,
		BaseURL:  "https://" + cfg.domains[0],
		Logger:   logger,
	}

	siteHandler, err := site.New(siteConfig, radioHandler)
	if err != nil {
		return err
	}

	siteServer := newServer(siteHandler, logger)
	siteServer.BaseContext = func(net.Listener) context.Context { return ctx }

	voiceServer := newServer(voiceHandler, logger)
	// only used in PROD. plain-HTTP server on port 80.
	var redirectServer *http.Server

	switch cfg.platform {
	case "DEV":
		err = listenDev(siteServer, logger)
	case "PROD":
		redirectServer, err = listenProd(ctx, cfg, siteServer, logger)
	default:
		// theoretically loadConfig should have caught anything that's not DEV or PROD
		err = fmt.Errorf("PLATFORM must be DEV or PROD, not %q", cfg.platform)
	}
	if err != nil {
		return err
	}

	// 127.0.0.1 so only the machine running the code can reach it.
	voiceListener, err := net.Listen("tcp", "127.0.0.1:8081")
	if err != nil {
		return fmt.Errorf("voice server: %w", err)
	}
	go func() {
		logger.Info("voice server starting", "addr", voiceListener.Addr())
		if err := voiceServer.Serve(voiceListener); err != nil && err != http.ErrServerClosed {
			logger.Error("voice server stopped", "error", err)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")

	shutdown(logger, siteServer, voiceServer, redirectServer)
	return nil
}

// Listendev starts DEV's site server, plain HTTP on 8080, with no
// certificates and no redirect. The port is taken here, before the
// goroutine, so if it's already in use the program stops now, instead of
// logging it and carrying on with no website.
func listenDev(siteServer *http.Server, logger *slog.Logger) error {
	ln, err := net.Listen("tcp", ":8080")
	if err != nil {
		return fmt.Errorf("site server: %w", err)
	}
	go func() {
		logger.Info("server starting", "addr", ln.Addr())
		if err := siteServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.Error("site server stopped", "error", err)
		}
	}()
	return nil
}

// Listenprod starts PROD's public servers on systemd's sockets, the site
// over TLS on 443, and on 80 the ACME challenges plus redirectToHTTPS. It
// returns the port-80 server so serve can shut it down.
func listenProd(ctx context.Context, cfg config, siteServer *http.Server, logger *slog.Logger) (*http.Server, error) {
	// systemd (as root) has already opened ports 80 and 443 and passed them
	// to us, so this process never needs permission to bind them itself
	httpListener, err := listenerFromFD(3, "http")
	if err != nil {
		return nil, fmt.Errorf("couldn't use port 80 socket from systemd: %w", err)
	}
	httpsListener, err := listenerFromFD(4, "https")
	if err != nil {
		return nil, fmt.Errorf("couldn't use port 443 socket from systemd: %w", err)
	}

	certmagic.DefaultACME.Agreed = true // accepts Let's Encrypt's terms of service
	certmagic.DefaultACME.Email = cfg.acmeEmail

	// magic manages certificates (cache, storage, renewal)
	// issuer obtains them from Let's Encrypt over ACME
	magic := certmagic.NewDefault()
	issuer := certmagic.NewACMEIssuer(magic, certmagic.DefaultACME)
	magic.Issuers = []certmagic.Issuer{issuer}

	// nested redirect within the challenger, anything not an acme goes to https
	redirectServer := newServer(issuer.HTTPChallengeHandler(redirectToHTTPS(cfg.domains)), logger)
	go func() {
		if err := redirectServer.Serve(httpListener); err != nil && err != http.ErrServerClosed {
			logger.Error("redirect server stopped", "error", err)
		}
	}()

	// port 443 serves the site over TLS. magic.TLSConfig picks the right
	// certificate during each handshake and answers TLS-ALPN challenges
	tlsConfig := magic.TLSConfig()
	// building the tls listener ourselves to have to add http/2, normally ListenAndServeTLS would
	// do this automagically
	tlsConfig.NextProtos = append(tlsConfig.NextProtos, "h2", "http/1.1")
	go func() {
		// wrap tcp listener in tls
		if err := siteServer.Serve(tls.NewListener(httpsListener, tlsConfig)); err != nil && err != http.ErrServerClosed {
			logger.Error("site server stopped", "error", err)
		}
	}()

	logger.Info("server starting", "http", httpListener.Addr(), "https", httpsListener.Addr())

	// now ask for certificates, certmagic would normally start its own listener but can't here obvs
	// so async will return and work in background, might be a small delay at start-up before
	// https handshakes start working

	if err := magic.ManageAsync(ctx, cfg.domains); err != nil {
		return nil, fmt.Errorf("couldn't start certificate management: %w", err)
	}
	return redirectServer, nil
}

// RedirectToHTTPS sends every request to the same path over HTTPS, on the
// host it asked for if that's one of domains, otherwise on domains[0].
func redirectToHTTPS(domains []string) http.Handler {
	// port 80 never serves the site, should just answer Let's Encrypt's HTTP-01
	// challenge and redirect everything else to HTTPS.

	redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := domains[0]
		// headers come from client so could be anything, so check for right domain
		if slices.Contains(domains, r.Host) {
			host = r.Host
		}
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusMovedPermanently)
	})
	return redirect
}

// Shutdown gives every server 5 seconds to finish. A nil one
// (DEV has no redirect server) is skipped.
func shutdown(logger *slog.Logger, servers ...*http.Server) {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, srv := range servers {
		if srv == nil {
			continue
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("server didn't shut down in time", "error", err)
		}
	}

}

// NewServer returns an http.Server with timeouts set, so clients can't hold
// connections open forever.
func newServer(handler http.Handler, logger *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 15 * time.Second, // protect against slow loris attacks where client sends headers overly slowly
		WriteTimeout:      15 * time.Second, // set here but radio stream updates using writeAndFlush
		IdleTimeout:       60 * time.Second,

		// used as a hook into any new connection made to the server, this is the only real chance to touch
		// the socket
		// only called once for each new connection before any request, adds some latency but
		// should be minimal
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			// to elaborate a bit more here, when the handler calls write data isn't sent immediately
			// kernel copies it into the socket's send buffer and returns. This data is sent by kernel but
			// kept around until listener confirms it arrives, in case it has to re-send. So if listener isn't
			// ackknowleding the buffer for each connection will fill up
			if err := setSendBuffer(c, sendBufferSize); err != nil {
				logger.Warn("couldn't limit the send buffer", "remote", c.RemoteAddr(), "error", err)
			}
			return ctx
		},
	}
}

// setSendBuffer sets the kernel's send buffer for c to size bytes. Setting it
// also stops the kernel growing it by itself, which is the point.
func setSendBuffer(c net.Conn, size int) error {
	// the connection arrives wrapped in TLS.
	// everything is a net.Conn apparently
	// net.Conn is just an interface so need to get at the tcp connection underneath
	if tlsConn, ok := c.(*tls.Conn); ok {
		c = tlsConn.NetConn()
	}

	// is this a tcp connection now? if so set the buffer size
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		return fmt.Errorf("not a TCP connection: %T", c)
	}
	return tcp.SetWriteBuffer(size)
}

// ListenerFromFD turns a socket that systemd opened for us into a net.Listener.
// File descriptors 0-2 are stdin/stdout/stderr, so systemd's sockets start at 3,
// in the order of the ListenStream lines in barry-blog.socket.
func listenerFromFD(fd uintptr, name string) (net.Listener, error) {
	return net.FileListener(os.NewFile(fd, name))
}
