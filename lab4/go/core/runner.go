package core

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// RunCLI parses standard broker flags, initializes Store, Authenticator, and Broker,
// and runs the given protocol Transport until SIGINT/SIGTERM.
func RunCLI(defaultAddr string, newTransport func(*Broker) Transport) {
	addr := flag.String("addr", defaultAddr, "Listen address")
	dataDir := flag.String("data", "data", "Directory for persisted topic JSON files")
	tokensPath := flag.String("tokens", "tokens.json", "Path to tokens JSON file (empty disables auth)")
	logPath := flag.String("log", "broker.log", "Path to broker log file (empty logs to stdout only)")
	flag.Parse()

	logOut := io.Writer(os.Stdout)
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open log file %q: %v\n", *logPath, err)
			os.Exit(1)
		}
		defer f.Close()
		logOut = io.MultiWriter(os.Stdout, f)
	}

	store, err := NewStore(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init store: %v\n", err)
		os.Exit(1)
	}

	var auth *Authenticator
	if *tokensPath != "" {
		auth, err = LoadAuthenticator(*tokensPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load tokens: %v\n", err)
			os.Exit(1)
		}
	}

	b := NewBroker(store, auth, logOut)
	transport := newTransport(b)

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		b.Close()
		fmt.Fprintf(os.Stderr, "listen %s: %v\n", *addr, err)
		os.Exit(1)
	}

	fmt.Printf("broker listening on %s (data=%s, tokens=%q, log=%q)\n",
		ln.Addr().String(), *dataDir, *tokensPath, *logPath)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	errCh := make(chan error, 1)
	go func() {
		errCh <- transport.Serve(ln)
	}()

	select {
	case <-sigCh:
		fmt.Println("\nshutting down broker...")
		b.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := transport.Shutdown(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "server shutdown: %v\n", err)
			os.Exit(1)
		}
	case err := <-errCh:
		b.Close()
		if err != nil {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			os.Exit(1)
		}
	}
}
