package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"cammut/internal/llm"
	"cammut/internal/netguard"
	"cammut/internal/vault"
)

// vaultSecretFor adapts the vault to the LLM client: a key with no policy row does not exist for it, one whose
// purpose or host list does not allow this host is "not allowed". The client re-asks on every attempt.
func vaultSecretFor(v *vault.Vault) func(name, purpose, host string) (string, error) {
	return func(name, purpose, host string) (string, error) {
		if _, ok := v.Policy(name); !ok {
			return "", llm.ErrNoKey
		}
		val, err := v.GetFor(name, purpose, host)
		if err != nil {
			return "", llm.ErrKeyNotAllowed
		}
		return val, nil
	}
}

// selfOrigins reports whether a provider origin is one of Cammut's own listeners, so a provider can never be pointed
// back at the gateway (a loop that would spend the key on itself). Wildcard and loopback listeners match every
// loopback spelling.
func selfOrigins(addrs ...string) func(netguard.Origin) bool {
	type hp struct{ host, port string }
	var own []hp
	for _, a := range addrs {
		if a == "" {
			continue
		}
		h, p, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		own = append(own, hp{h, p})
	}
	loopbackName := func(h string) bool {
		if h == "localhost" {
			return true
		}
		ip, err := netip.ParseAddr(h)
		return err == nil && ip.IsLoopback()
	}
	return func(o netguard.Origin) bool {
		for _, s := range own {
			if o.Port != s.port {
				continue
			}
			ip, err := netip.ParseAddr(s.host)
			wild := s.host == "" || (err == nil && ip.IsUnspecified())
			if o.Host == s.host || ((wild || loopbackName(s.host)) && loopbackName(o.Host)) {
				return true
			}
		}
		return false
	}
}

// serveWhenReady serves h on addr as soon as the address exists. A docker bridge address appears only when its
// network is up, which may be after Cammut starts: the wait is logged on every attempt and never blocks or kills the
// process. The returned server is already running its wait loop; Shutdown stops it in any state.
func serveWhenReady(ctx context.Context, addr string, h http.Handler, log *slog.Logger, retry time.Duration, listen func(string) (net.Listener, error)) *http.Server {
	srv := newServer(addr, h)
	go func() {
		for {
			ln, err := listen(addr)
			if err == nil {
				log.Info("llm listener up", "addr", addr)
				if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Error("llm listener stopped", "addr", addr, "err", err.Error())
				}
				return
			}
			log.Warn("llm-listen "+addr+": waiting for the address", "err", err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
		}
	}()
	return srv
}
