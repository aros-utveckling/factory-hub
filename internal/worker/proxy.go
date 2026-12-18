package worker

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// boxProxy is the box's only way out (WK-32). It listens on a Unix
// socket that is mounted into the box, where box-init offers it on
// 127.0.0.1:3128. It allows CONNECT to port 443 of listed hosts only. It
// resolves names itself and dials the address it checked, so a second
// lookup can't point elsewhere. Every refusal goes to the run's log.
type boxProxy struct {
	l     net.Listener
	srv   *http.Server
	allow map[string]bool
	// denyNames and denyIPs are the hub and this machine.
	denyNames map[string]bool
	denyIPs   map[netip.Addr]bool
	logf      func(string, ...any)

	mu      sync.Mutex
	refused map[string]int
}

var (
	cgnat   = netip.MustParsePrefix("100.64.0.0/10")
	uniqueL = netip.MustParsePrefix("fc00::/7")
)

// localAddr says whether ip is this machine, the local network or not a
// public unicast address.
func localAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		cgnat.Contains(ip) || uniqueL.Contains(ip)
}

// startProxy listens on sock. hubURL's host is refused even when listed.
func startProxy(sock string, allow []string, hubURL string, logf func(string, ...any)) (*boxProxy, error) {
	p := &boxProxy{allow: map[string]bool{}, denyNames: map[string]bool{}, denyIPs: map[netip.Addr]bool{}, logf: logf, refused: map[string]int{}}
	for _, h := range allow {
		p.allow[strings.ToLower(h)] = true
	}
	for _, n := range []string{"localhost", "host.containers.internal", "host.docker.internal"} {
		p.denyNames[n] = true
	}
	if hn, err := os.Hostname(); err == nil {
		p.denyNames[strings.ToLower(hn)] = true
	}
	if u, err := url.Parse(hubURL); err == nil && u.Hostname() != "" {
		hub := strings.ToLower(u.Hostname())
		p.denyNames[hub] = true
		if ip, err := netip.ParseAddr(hub); err == nil {
			p.denyIPs[ip.Unmap()] = true
		} else if ips, err := net.DefaultResolver.LookupNetIP(context.Background(), "ip", hub); err == nil {
			for _, ip := range ips {
				p.denyIPs[ip.Unmap()] = true
			}
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if pfx, err := netip.ParsePrefix(a.String()); err == nil {
				p.denyIPs[pfx.Addr().Unmap()] = true
			}
		}
	}
	os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		return nil, fmt.Errorf("box network: %w", err)
	}
	// The box user is another uid; the folder above keeps others out.
	if err := os.Chmod(sock, 0o666); err != nil {
		l.Close()
		return nil, fmt.Errorf("box network: %w", err)
	}
	p.l = l
	p.srv = &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 10 * time.Second}
	go p.srv.Serve(l)
	return p, nil
}

func (p *boxProxy) Close() {
	if p != nil {
		p.srv.Close()
	}
}

func (p *boxProxy) refuse(w http.ResponseWriter, host, why string) {
	p.mu.Lock()
	p.refused[host]++
	p.mu.Unlock()
	p.logf("box network: refused %s: %s", host, why)
	http.Error(w, "refused by the factory-worker box proxy: "+why, http.StatusForbidden)
}

func (p *boxProxy) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		p.refuse(w, r.Host, "only HTTPS (CONNECT to port 443) is allowed")
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != "443" {
		p.refuse(w, r.Host, "only port 443 is allowed")
		return
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	switch {
	case p.denyNames[host]:
		p.refuse(w, r.Host, "the hub and this machine are never allowed")
		return
	case !p.allow[host]:
		p.refuse(w, r.Host, "not in the project's allowlist")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		p.refuse(w, r.Host, "the name does not resolve")
		return
	}
	for _, ip := range ips {
		if p.denyIPs[ip.Unmap()] {
			p.refuse(w, r.Host, "it resolves to the hub or this machine ("+ip.String()+")")
			return
		}
		if localAddr(ip) {
			p.refuse(w, r.Host, "it resolves to a local address ("+ip.String()+")")
			return
		}
	}
	up, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(r.Context(), "tcp", netip.AddrPortFrom(ips[0].Unmap(), 443).String())
	if err != nil {
		http.Error(w, "connect failed", http.StatusBadGateway)
		return
	}
	c, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		up.Close()
		return
	}
	fmt.Fprint(c, "HTTP/1.1 200 Connection established\r\n\r\n")
	if n := buf.Reader.Buffered(); n > 0 {
		b, _ := buf.Reader.Peek(n)
		up.Write(b)
	}
	pipe(c, up)
}

// pipe copies both ways until one side ends.
func pipe(a, b net.Conn) {
	go func() { io.Copy(a, b); a.Close() }()
	io.Copy(b, a)
	b.Close()
}
