package outbound

// tsubasa outbound: native streams client (github.com/AFK-in-RL/tsubasa/relay)
// embedded in the mihomo core. TCP goes over relay streams (OpenStream),
// UDP over datagram flows (OpenUDP). The wire sockets are opened by the
// relay client itself; on Android they must bypass the VPN tunnel, which is
// what relay.Config.Control is for: it has the same signature as
// dialer.DefaultSocketHook, the hook lib_android.go installs to call
// VpnService.protect(fd). Passing it through is the whole anti-loop story
// for the UDP transport (faketcp does not route through Control, so this
// outbound only accepts udp/auto-with-udp semantics for now).

import (
	"context"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
	"github.com/AFK-in-RL/tsubasa/link"
	"github.com/AFK-in-RL/tsubasa/relay"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
)

type Tsubasa struct {
	*Base
	option *TsubasaOption

	mu        sync.Mutex
	client    *relay.Client
	cancel    context.CancelFunc
	createdAt time.Time
	idle      *idleCloser
	// clientDone is closed when the current client is invalidated, so a
	// dial waiting in waitStreams wakes immediately instead of polling a
	// dead client until the 20s timeout.
	clientDone chan struct{}
	// dialing counts dialOnce attempts in flight (waitStreams/open), so
	// CloseIdle can tell a fresh handshake apart from established conns.
	dialing int
	// prewarmMu serialises wake-up pre-dials: SCREEN_ON, USER_PRESENT
	// and the clock-gap watchdog can all fire within seconds, and only
	// one prewarm loop per node may run.
	prewarmMu sync.Mutex
}

type TsubasaOption struct {
	BasicOption
	Name     string `proxy:"name"`
	Server   string `proxy:"server"`
	Port     int    `proxy:"port"`
	Password string `proxy:"password"`
	UDP      bool   `proxy:"udp,omitempty"`
	// Transport: "" / "udp" (default). "faketcp"/"auto" are rejected for
	// now: fake-TCP wire sockets do not pass through Config.Control, so on
	// Android they would loop into the tunnel.
	Transport string `proxy:"transport,omitempty"`
	// Obfs accepts both bejiba-style strings ("tls"/"none"/"plain") and booleans.
	Obfs       tsubasaObfs `proxy:"obfs,omitempty"`
	ObfsPrefix string      `proxy:"obfs-prefix,omitempty"`
	Look       string      `proxy:"look,omitempty"`
	LookName   string      `proxy:"look-name,omitempty"`
	FEC        *bool       `proxy:"fec,omitempty"`
	HARQ       *bool       `proxy:"harq,omitempty"`
	Streams    *bool       `proxy:"streams,omitempty"`
	Paths      int         `proxy:"paths,omitempty"`
	// Also: extra server addresses (official also=), IP literals with
	// optional :port, comma-separated entries already split. The relay
	// client opens paths to every address in one session (dual-stack).
	Also []string `proxy:"also,omitempty"`
	MTU        int         `proxy:"mtu,omitempty"`
	Window     string      `proxy:"window,omitempty"`
	Policy     string      `proxy:"policy,omitempty"`
	// Log forwards the relay client's internal log into mihomo's debug log.
	// Default off: session up/down still goes through mihomo info log.
	Log *bool `proxy:"log,omitempty"`
}

// tsubasaObfs is the flexible obfs option: true/false, or "tls" (obfs on with
// TLS-record prefix), "none"/"plain" (obfs on, random prefix), "off".
type tsubasaObfs struct {
	Set     bool
	Enabled bool
	Prefix  string
}

func (o *tsubasaObfs) UnmarshalText(text []byte) error {
	v := strings.ToLower(strings.TrimSpace(string(text)))
	o.Set = true
	switch v {
	case "", "false", "off", "no", "0":
		o.Enabled = false
	case "true", "on", "yes", "1":
		o.Enabled = true
	case "tls":
		o.Enabled, o.Prefix = true, "tls"
	case "none", "plain", "random":
		o.Enabled, o.Prefix = true, "none"
	default:
		return fmt.Errorf("obfs 取值 %q 不合法，可用 true/false/tls/none", v)
	}
	return nil
}

// relayLogWriter forwards relay log lines into mihomo's debug log.
type relayLogWriter struct{ name string }

func (w relayLogWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			log.Debugln("[Tsubasa] %s relay: %s", w.name, line)
		}
	}
	return len(p), nil
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// noopPacketIO is the application side of a streams-only client: no TUN, no
// packet forwarding, streams/datagrams only. ReadPacket parks until woken.
type noopPacketIO struct {
	wake chan struct{}
	once sync.Once
}

func newNoopPacketIO() *noopPacketIO {
	return &noopPacketIO{wake: make(chan struct{}, 1)}
}

func (n *noopPacketIO) ReadPacket() ([]byte, error) {
	select {
	case <-n.wake:
		return nil, relay.ErrNoPacket
	case <-time.After(30 * time.Second):
		return nil, relay.ErrNoPacket
	}
}

func (n *noopPacketIO) WritePacket(pkt []byte) error { return nil }

func (n *noopPacketIO) Close() error {
	n.once.Do(func() { close(n.wake) })
	return nil
}

func (n *noopPacketIO) WakeRead() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

func obfsPrefix(opt *TsubasaOption) string {
	if opt.ObfsPrefix != "" {
		return opt.ObfsPrefix
	}
	return opt.Obfs.Prefix
}

func relayLogger(opt *TsubasaOption) *stdlog.Logger {
	if boolOr(opt.Log, false) {
		return stdlog.New(relayLogWriter{name: opt.Name}, "", 0)
	}
	// Non-nil discard logger: also silences relay's operator notices, which
	// would otherwise go to the standard logger and bypass mihomo log-level.
	return stdlog.New(io.Discard, "", 0)
}

// parseTsubasaAlso parses one also= entry: an IP literal, optionally with
// :port (IPv6 with port in [brackets]:port form). Hostnames are rejected,
// matching official also= semantics; no port means the main server port.
func parseTsubasaAlso(entry string, defaultPort int) (*net.UDPAddr, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return nil, fmt.Errorf("空条目")
	}
	if ip, err := netip.ParseAddr(entry); err == nil {
		return &net.UDPAddr{IP: ip.AsSlice(), Port: defaultPort}, nil
	}
	host, portStr, err := net.SplitHostPort(entry)
	if err != nil {
		return nil, fmt.Errorf("want IP addresses, or IP:PORT, by commas")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return nil, fmt.Errorf("want IP addresses, or IP:PORT, by commas（不接受域名）")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 0xFFFF {
		return nil, fmt.Errorf("端口 %q 不合法（1-65535）", portStr)
	}
	return &net.UDPAddr{IP: ip.AsSlice(), Port: port}, nil
}

func (t *Tsubasa) startLocked(ctx context.Context) (*relay.Client, error) {
	if t.client != nil {
		return t.client, nil
	}
	opt := t.option

	serverIP, err := netip.ParseAddr(opt.Server)
	if err != nil {
		serverIP, err = resolveIPWithResolver(ctx, opt.Server, t.prefer, resolver.ProxyServerHostResolver)
		if err != nil {
			return nil, fmt.Errorf("tsubasa %s: 解析服务器地址失败: %w", opt.Name, err)
		}
	}
	server := &net.UDPAddr{IP: serverIP.AsSlice(), Port: opt.Port}

	paths := opt.Paths
	if paths <= 0 {
		paths = 4
	}
	winStr := opt.Window
	if winStr == "" {
		winStr = "auto"
	}
	win, err := relay.ParseWindowIPTotal(winStr)
	if err != nil {
		return nil, fmt.Errorf("tsubasa %s: window 参数不合法: %w", opt.Name, err)
	}
	polStr := opt.Policy
	if polStr == "" {
		polStr = "auto"
	}
	pol, err := relay.ParsePolicy(polStr)
	if err != nil {
		return nil, fmt.Errorf("tsubasa %s: policy 参数不合法: %w", opt.Name, err)
	}
	mtu := opt.MTU
	if mtu <= 0 {
		mtu = 1452
	}
	cfg := relay.Config{
		PSK:        crypto.DerivePSK(opt.Password),
		Win:        win,
		MaxWire:    mtu,
		Policy:     pol,
		Calibrate:  true,
		FEC:        relay.FECConfig{Enabled: boolOr(opt.FEC, true), HARQ: boolOr(opt.HARQ, true)},
		Obfs:       opt.Obfs.Enabled,
		ObfsPrefix: obfsPrefix(opt),
		Look:       opt.Look,
		LookName:   opt.LookName,
		Transport:  "udp",
		Paths:      paths,
		Logger:     relayLogger(opt),
		OnSession: func(server string, streams bool) {
			log.Infoln("[Tsubasa] %s session with %s streams=%v", opt.Name, server, streams)
		},
	}
	// Android anti-loop + interface/routing-mark: SocketControlFor gives
	// VpnService.protect when the hook is installed (Android), otherwise the
	// per-proxy interface-name/routing-mark. relay calls Control on every
	// wire socket it opens.
	cfg.Control = dialer.SocketControlFor(opt.Interface, opt.RoutingMark, serverIP)
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("tsubasa %s: %w", opt.Name, err)
	}

	servers := []*net.UDPAddr{server}
	for _, entry := range opt.Also {
		addr, err := parseTsubasaAlso(entry, opt.Port)
		if err != nil {
			return nil, fmt.Errorf("tsubasa %s: also %q 不合法: %w", opt.Name, entry, err)
		}
		servers = append(servers, addr)
	}
	client := relay.NewPacketClient(newNoopPacketIO(), servers, cfg, 15*time.Second)
	runCtx, cancel := context.WithCancel(context.Background())
	t.client = client
	t.cancel = cancel
	t.createdAt = time.Now()
	t.clientDone = make(chan struct{})
	// Start blocks until the first session is made; run it aside so a dead
	// server surfaces as waitStreams timeout instead of a hung DialContext.
	// A Start error invalidates the cached client so the next dial rebuilds
	// instead of reusing a dead session forever (lock-screen/Doze freeze).
	go func() {
		if err := client.Start(runCtx); err != nil {
			log.Warnln("[Tsubasa] %s start: %v", opt.Name, err)
			t.invalidate(client)
		}
	}()
	return client, nil
}

// invalidate drops client from the cache if it is still the current one and
// cancels its run context. Pointer comparison makes concurrent invalidations
// (many dials failing at once, Start error racing a retry) collapse into a
// single teardown; the next dial creates exactly one replacement because
// startLocked runs under t.mu.
func (t *Tsubasa) invalidate(client *relay.Client) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if client != nil && t.client != client {
		return
	}
	if t.cancel != nil {
		t.cancel()
	}
	t.cancel = nil
	t.client = nil
	t.createdAt = time.Time{}
	if t.clientDone != nil {
		close(t.clientDone)
		t.clientDone = nil
	}
}

// errClientInvalidated marks a waitStreams failure caused by the client
// being invalidated from outside the dial (CloseIdle on suspend/resume,
// Start error, idle expiry). It is always retryable: the session was
// pulled away, not proven unreachable, so one rebuild is warranted even
// for a brand-new client.
var errClientInvalidated = errors.New("tsubasa client invalidated while dialing")

// isCurrent reports whether client is still the cached session.
func (t *Tsubasa) isCurrent(client *relay.Client) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return client != nil && t.client == client
}

// clientAge reports how long client has been the cached session.
func (t *Tsubasa) clientAge(client *relay.Client) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != client || t.createdAt.IsZero() {
		return 0
	}
	return time.Since(t.createdAt)
}

// staleAfter is how old a cached client must be before a waitStreams timeout
// is treated as a dead session worth one rebuild-and-retry. A fresh client
// timing out means the server is unreachable; retrying would just double the
// wait. An old client timing out is the lock-screen case: NAT mapping gone,
// session silently dead, StreamsAvailable still true.
const staleAfter = 30 * time.Second

// dialOnce runs one attempt: get/create client, wait for streams, open.
// retryable reports whether the failure looks like a dead cached session
// (old client, externally invalidated client, or OpenStream/OpenUDP
// error) rather than an unreachable server or a cancelled context.
// failed is the exact client the attempt used, so withRetry invalidates
// that pointer and never a replacement another dial already rebuilt.
func (t *Tsubasa) dialOnce(ctx context.Context, open func(*relay.Client) error) (retryable bool, failed *relay.Client, err error) {
	t.mu.Lock()
	client, err := t.startLocked(ctx)
	if err != nil {
		t.mu.Unlock()
		return false, nil, err
	}
	// Count as dialing under the same lock that published the client, so
	// CloseIdle never sees a fresh client with dialing==0 mid-handshake.
	t.dialing++
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.dialing--
		t.mu.Unlock()
	}()
	if err := t.waitStreams(ctx, client); err != nil {
		if ctx.Err() != nil {
			return false, client, err
		}
		if errors.Is(err, errClientInvalidated) || !t.isCurrent(client) {
			// Pulled away from outside (suspend/resume CloseIdle, Start
			// error): retry once on a fresh client regardless of age.
			// The age gate below is only for a plain timeout, where a
			// fresh client means the server is simply unreachable.
			return true, client, err
		}
		return t.clientAge(client) > staleAfter, client, err
	}
	// Dead-session check: OpenStream returns instantly even on a session
	// whose NAT mapping died during lock-screen freeze (StreamsAvailable
	// stays true, writes go nowhere, the app hangs). The relay itself
	// judges paths dead after unanswered keepalive questions; if every
	// active path is dead on an old client, treat it as a dead session
	// and rebuild once instead of handing out a black-hole conn. Fresh
	// clients are exempt (paths still measuring / server unreachable
	// surfaces via waitStreams), which also caps this at one rebuild.
	if t.clientAge(client) > staleAfter && pathsAllDead(client.Paths()) {
		return true, client, fmt.Errorf("tsubasa %s: 会话路径全部无响应（锁屏/冻结后映射失效），重建会话", t.option.Name)
	}
	if err := open(client); err != nil {
		if ctx.Err() != nil {
			return false, client, err
		}
		return true, client, err
	}
	return false, client, nil
}

// withRetry runs attempt, and on a dead-session failure invalidates the
// cached client and retries exactly once. One retry per dial plus
// pointer-checked invalidation keeps a wake-up thundering herd from turning
// into a rebuild storm: all concurrent dials share the single replacement.
func (t *Tsubasa) withRetry(ctx context.Context, attempt func() (bool, *relay.Client, error)) error {
	retryable, failed, err := attempt()
	if err == nil || !retryable {
		return err
	}
	log.Infoln("[Tsubasa] %s session looks dead (%v), rebuilding once", t.option.Name, err)
	// Invalidate the client that actually failed, pointer-checked: if a
	// concurrent dial already rebuilt the session, this is a no-op and
	// the retry below shares that single replacement instead of killing
	// it. Never invalidate(nil) here: that would drop whatever is
	// current now, which may be someone else's fresh client.
	if failed != nil {
		t.invalidate(failed)
	}
	_, _, err = attempt()
	return err
}

// waitStreams blocks until the session carries streams or ctx/timeout
// hits. If the client is invalidated from outside while waiting, it
// returns errClientInvalidated immediately (via clientDone, with the
// pointer check as fallback) instead of polling a dead client for the
// full dialWaitTimeout.
func (t *Tsubasa) waitStreams(ctx context.Context, client *relay.Client) error {
	t.mu.Lock()
	if t.client != client {
		t.mu.Unlock()
		return fmt.Errorf("tsubasa %s: %w", t.option.Name, errClientInvalidated)
	}
	done := t.clientDone
	t.mu.Unlock()
	deadline := time.Now().Add(dialWaitTimeout)
	for {
		if !t.isCurrent(client) {
			return fmt.Errorf("tsubasa %s: %w", t.option.Name, errClientInvalidated)
		}
		if client.StreamsAvailable() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("tsubasa %s: %s 内未建立会话（服务器不可达，或密码/obfs/fec 参数与服务端不一致）", t.option.Name, dialWaitTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return fmt.Errorf("tsubasa %s: %w", t.option.Name, errClientInvalidated)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// dialWaitTimeout caps how long one dial waits for a fresh session.
// The relay handshake retries internally with backoff (200ms..3s), so
// 12s already covers many attempts on a lossy mobile link; the old 20s
// only made a dead server / dead wake-up session hang apps longer.
// A timeout does not invalidate the client: Start keeps retrying in
// the background and the next dial can still succeed on it.
const dialWaitTimeout = 12 * time.Second

// pathsAllDead reports whether the relay judges every carrying path
// dead (keepalive questions asked and unanswered). No paths (no
// session yet) is not dead: waitStreams owns that case.
func pathsAllDead(paths []link.PathStat) bool {
	if len(paths) == 0 {
		return false
	}
	active := 0
	for _, p := range paths {
		if !p.Active {
			continue
		}
		active++
		if !p.Dead {
			return false
		}
	}
	if active > 0 {
		return true
	}
	for _, p := range paths {
		if !p.Dead {
			return false
		}
	}
	return true
}

// PrewarmWake proactively rebuilds the session after wake-up (screen
// on / unlock / Doze exit / process thaw) so the first user dial hits
// a live session instead of discovering a dead NAT mapping itself.
// CloseIdle first drops the possibly-dead cached client (sparing a
// fresh handshake already in flight); then dial attempts wait for
// streams with backoff, because Wi-Fi/cellular often needs a few
// seconds to come back after unlock. Bounded by ctx; concurrent
// calls collapse into one loop.
func (t *Tsubasa) PrewarmWake(ctx context.Context) error {
	if !t.prewarmMu.TryLock() {
		log.Infoln("[Tsubasa] %s wake pre-dial already running, skip", t.option.Name)
		return nil
	}
	defer t.prewarmMu.Unlock()
	t.idle.acquire()
	defer t.idle.release()
	t.CloseIdle()
	start := time.Now()
	backoffs := []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}
	for attempt := 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := t.withRetry(attemptCtx, func() (bool, *relay.Client, error) {
			return t.dialOnce(attemptCtx, func(*relay.Client) error { return nil })
		})
		cancel()
		if err == nil {
			log.Infoln("[Tsubasa] %s wake pre-dial ok (attempt %d, %s)", t.option.Name, attempt, time.Since(start).Round(time.Millisecond))
			return nil
		}
		if ctx.Err() != nil || attempt > len(backoffs) {
			log.Warnln("[Tsubasa] %s wake pre-dial failed after %d attempt(s), %s: %v (next user dial will retry)", t.option.Name, attempt, time.Since(start).Round(time.Millisecond), err)
			return err
		}
		log.Infoln("[Tsubasa] %s wake pre-dial attempt %d failed (%v), retry in %s", t.option.Name, attempt, err, backoffs[attempt-1])
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoffs[attempt-1]):
		}
	}
}

// DialContext deliberately stays on OpenStream even though relay 313.43
// adds OpenNamed (first-visit pre-connect). That API is for a TUN client
// that sees a DNS query before its answer: it tells the server which
// resolver it asked so the server can connect a round trip early. A
// mihomo outbound runs after DNS: under fake-ip metadata.Host already
// carries the domain (RemoteAddress prefers Host over the fake DstIP),
// and OpenStream hands that name to the server, which resolves it there
// (relay dialTarget) -- there is no client DNS round trip left to save.
// OpenNamed would only force a hardcoded resolver, IPv4/public addresses
// only, and a deferred NoAddress failure on first Read, bypassing
// mihomo DNS policy (hosts, nameserver-policy, DoH). Not wired.
func (t *Tsubasa) DialContext(ctx context.Context, metadata *C.Metadata) (C.Conn, error) {
	t.idle.acquire()
	var conn net.Conn
	err := t.withRetry(ctx, func() (bool, *relay.Client, error) {
		return t.dialOnce(ctx, func(client *relay.Client) error {
			c, err := client.OpenStream(metadata.RemoteAddress())
			if err != nil {
				return fmt.Errorf("tsubasa %s: 打开到 %s 的流失败: %w", t.option.Name, metadata.RemoteAddress(), err)
			}
			conn = c
			return nil
		})
	})
	if err != nil {
		t.idle.release()
		return nil, err
	}
	return NewConn(t.idle.trackConn(conn), t), nil
}

func (t *Tsubasa) ListenPacketContext(ctx context.Context, metadata *C.Metadata) (C.PacketConn, error) {
	if err := t.ResolveUDP(ctx, metadata); err != nil {
		return nil, err
	}
	t.idle.acquire()
	var flow relay.DatagramFlow
	err := t.withRetry(ctx, func() (bool, *relay.Client, error) {
		return t.dialOnce(ctx, func(client *relay.Client) error {
			fl, err := client.OpenUDP(metadata.RemoteAddress())
			if err != nil {
				return fmt.Errorf("tsubasa %s: 打开到 %s 的 UDP 流失败: %w", t.option.Name, metadata.RemoteAddress(), err)
			}
			flow = fl
			return nil
		})
	})
	if err != nil {
		t.idle.release()
		return nil, err
	}
	pc := &tsubasaPacketConn{flow: flow, remote: metadata.UDPAddr()}
	return NewPacketConn(t.idle.trackPacketConn(pc), t), nil
}

type tsubasaPacketConn struct {
	flow   relay.DatagramFlow
	remote *net.UDPAddr
}

func (p *tsubasaPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	pkt, err := p.flow.ReadDatagram()
	if err != nil {
		return 0, nil, err
	}
	return copy(b, pkt), p.remote, nil
}

func (p *tsubasaPacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	if err := p.flow.SendDatagram(b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (p *tsubasaPacketConn) Close() error                       { return p.flow.Close() }
func (p *tsubasaPacketConn) LocalAddr() net.Addr                { return &net.UDPAddr{} }
func (p *tsubasaPacketConn) SetDeadline(t time.Time) error      { return p.flow.SetReadDeadline(t) }
func (p *tsubasaPacketConn) SetReadDeadline(t time.Time) error  { return p.flow.SetReadDeadline(t) }
func (p *tsubasaPacketConn) SetWriteDeadline(t time.Time) error { return nil }

func (t *Tsubasa) Close() error {
	t.invalidate(nil)
	return nil
}

func NewTsubasa(option TsubasaOption) (*Tsubasa, error) {
	name := option.Name
	if option.Server == "" {
		return nil, fmt.Errorf("tsubasa %s: 缺少 server", name)
	}
	if option.Port <= 0 || option.Port > 0xffff {
		return nil, fmt.Errorf("tsubasa %s: port %d 不合法（1-65535）", name, option.Port)
	}
	if option.Password == "" {
		return nil, fmt.Errorf("tsubasa %s: 缺少 password", name)
	}
	switch strings.ToLower(option.Transport) {
	case "", "udp":
	default:
		return nil, fmt.Errorf("tsubasa %s: transport %q 不支持（只支持 udp；faketcp 的套接字不走 Android protect，会回环进隧道）", name, option.Transport)
	}
	if option.Streams != nil && !*option.Streams {
		return nil, fmt.Errorf("tsubasa %s: streams=false 不支持（本出站是纯 streams 模式，没有 TUN 包转发）", name)
	}
	if option.Paths < 0 || option.Paths > 16 {
		return nil, fmt.Errorf("tsubasa %s: paths %d 不合法（0=默认4，最大16）", name, option.Paths)
	}
	if option.MTU < 0 || option.MTU > 65535 {
		return nil, fmt.Errorf("tsubasa %s: mtu %d 不合法（0=默认1452）", name, option.MTU)
	}
	switch option.ObfsPrefix {
	case "", "none", "tls":
	default:
		return nil, fmt.Errorf("tsubasa %s: obfs-prefix %q 不合法，可用 none/tls", name, option.ObfsPrefix)
	}
	switch option.Look {
	case "":
		if option.LookName != "" {
			return nil, fmt.Errorf("tsubasa %s: look-name 需要同时设置 look", name)
		}
	case "quic":
		if option.Obfs.Enabled {
			return nil, fmt.Errorf("tsubasa %s: look=quic 与 obfs 不能同时开，二选一", name)
		}
	case "tls":
		return nil, fmt.Errorf("tsubasa %s: look=tls 只用于 faketcp，UDP 下请用 look=quic", name)
	default:
		return nil, fmt.Errorf("tsubasa %s: look %q 不合法，可用 quic", name, option.Look)
	}
	if option.Window != "" {
		if _, err := relay.ParseWindowIPTotal(option.Window); err != nil {
			return nil, fmt.Errorf("tsubasa %s: window 参数不合法: %w", name, err)
		}
	}
	if option.Policy != "" {
		if _, err := relay.ParsePolicy(option.Policy); err != nil {
			return nil, fmt.Errorf("tsubasa %s: policy 参数不合法: %w", name, err)
		}
	}
	addr := net.JoinHostPort(option.Server, strconv.Itoa(option.Port))
	t := &Tsubasa{
		Base: NewBase(BaseOption{
			Name:         option.Name,
			Addr:         addr,
			Type:         C.Tsubasa,
			ProviderName: option.ProviderName,
			UDP:          option.UDP,
			TFO:          option.TFO,
			MPTCP:        option.MPTCP,
			Interface:    option.Interface,
			RoutingMark:  option.RoutingMark,
			Prefer:       option.IPVersion,
		}),
		option: &option,
	}
	// Idle expiry (no open conns for quicIdleTimeout, same as the QUIC
	// outbounds) tears the session down so a later dial starts fresh
	// instead of trusting a NAT mapping that may already be gone.
	t.idle = newIdleCloser(quicIdleTimeout, func() { t.invalidate(nil) })
	return t, nil
}
