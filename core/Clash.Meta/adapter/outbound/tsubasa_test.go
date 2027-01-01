package outbound

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AFK-in-RL/tsubasa/link"
	"github.com/AFK-in-RL/tsubasa/relay"
)

func fakeTsubasa(t *testing.T) (*Tsubasa, *relay.Client, *bool) {
	t.Helper()
	out, err := NewTsubasa(TsubasaOption{Name: "t", Server: "127.0.0.1", Port: 15300, Password: "x"})
	if err != nil {
		t.Fatal(err)
	}
	client := relay.NewPacketClient(newNoopPacketIO(), []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 15300}}, relay.Config{}, time.Second)
	cancelled := false
	out.client = client
	out.cancel = func() { cancelled = true }
	out.createdAt = time.Now()
	out.clientDone = make(chan struct{})
	return out, client, &cancelled
}

func TestTsubasaInvalidatePointerChecked(t *testing.T) {
	out, client, cancelled := fakeTsubasa(t)
	other := relay.NewPacketClient(newNoopPacketIO(), nil, relay.Config{}, time.Second)
	out.invalidate(other) // stale pointer: must not drop current
	if out.client != client || *cancelled {
		t.Fatal("invalidate with stale pointer dropped current client")
	}
	out.invalidate(client)
	if out.client != nil || !*cancelled {
		t.Fatal("invalidate did not drop and cancel current client")
	}
}

func TestTsubasaCloseIdleDropsSession(t *testing.T) {
	out, _, cancelled := fakeTsubasa(t)
	out.idle.acquire() // active conn: idle-only close would no-op, force must not
	out.CloseIdle()
	if out.client != nil || !*cancelled {
		t.Fatal("CloseIdle did not force-drop the cached session")
	}
	var _ IdleCloser = out
}

func TestTsubasaWithRetryOnce(t *testing.T) {
	out, client, _ := fakeTsubasa(t)
	attempts := 0
	err := out.withRetry(context.Background(), func() (bool, *relay.Client, error) {
		attempts++
		if attempts == 1 {
			return true, client, errors.New("dead session")
		}
		return false, nil, nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("retry: err=%v attempts=%d", err, attempts)
	}
	if out.client == client {
		t.Fatal("withRetry did not invalidate the dead client before retrying")
	}

	// Non-retryable failures are not retried.
	attempts = 0
	err = out.withRetry(context.Background(), func() (bool, *relay.Client, error) {
		attempts++
		return false, nil, errors.New("unreachable")
	})
	if err == nil || attempts != 1 {
		t.Fatalf("non-retryable: err=%v attempts=%d", err, attempts)
	}

	// Retryable twice still stops after one retry (no storm).
	attempts = 0
	err = out.withRetry(context.Background(), func() (bool, *relay.Client, error) {
		attempts++
		return true, nil, errors.New("still dead")
	})
	if err == nil || attempts != 2 {
		t.Fatalf("retry cap: err=%v attempts=%d", err, attempts)
	}
}

func TestTsubasaClientAge(t *testing.T) {
	out, client, _ := fakeTsubasa(t)
	out.createdAt = time.Now().Add(-time.Minute)
	if out.clientAge(client) <= staleAfter {
		t.Fatal("old client not reported stale")
	}
	other := relay.NewPacketClient(newNoopPacketIO(), nil, relay.Config{}, time.Second)
	if out.clientAge(other) != 0 {
		t.Fatal("unknown client age must be 0 (not retryable)")
	}
}

func TestTsubasaObfsForms(t *testing.T) {
	for in, want := range map[string][2]any{"true": {true, ""}, "tls": {true, "tls"}, "none": {true, "none"}, "false": {false, ""}} {
		var o tsubasaObfs
		if err := o.UnmarshalText([]byte(in)); err != nil {
			t.Fatal(in, err)
		}
		if o.Enabled != want[0] || o.Prefix != want[1] {
			t.Fatalf("%s: got %+v", in, o)
		}
	}
	var o tsubasaObfs
	if err := o.UnmarshalText([]byte("bogus")); err == nil {
		t.Fatal("bogus obfs accepted")
	}
}

func TestNewTsubasaValidation(t *testing.T) {
	base := TsubasaOption{Name: "t", Server: "127.0.0.1", Port: 15300, Password: "x"}
	if _, err := NewTsubasa(base); err != nil {
		t.Fatal(err)
	}
	for _, mut := range []func(*TsubasaOption){
		func(o *TsubasaOption) { o.Password = "" },
		func(o *TsubasaOption) { o.Transport = "faketcp" },
		func(o *TsubasaOption) { o.Paths = 99 },
		func(o *TsubasaOption) { o.Look = "tls" },
		func(o *TsubasaOption) { o.ObfsPrefix = "bogus" },
	} {
		o := base
		mut(&o)
		if _, err := NewTsubasa(o); err == nil {
			t.Fatalf("invalid option accepted: %+v", o)
		}
	}
}

// waitDialing blocks until dialOnce has registered itself as dialing.
func waitDialing(t *testing.T, out *Tsubasa) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out.mu.Lock()
		d := out.dialing
		out.mu.Unlock()
		if d > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("dialOnce never registered as dialing")
}

type dialResult struct {
	retryable bool
	failed    *relay.Client
	err       error
}

func dialAsync(out *Tsubasa) chan dialResult {
	ch := make(chan dialResult, 1)
	go func() {
		retryable, failed, err := out.dialOnce(context.Background(), func(*relay.Client) error {
			return errors.New("open must not be reached")
		})
		ch <- dialResult{retryable, failed, err}
	}()
	return ch
}

func recvDial(t *testing.T, ch chan dialResult) dialResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("dial did not return within 2s (dead-client wait?)")
		return dialResult{}
	}
}

// Invalidate during waitStreams must return immediately with the
// retryable sentinel, not after the 20s session timeout.
func TestTsubasaWaitStreamsInvalidatedReturnsImmediately(t *testing.T) {
	out, client, _ := fakeTsubasa(t)
	errCh := make(chan error, 1)
	go func() { errCh <- out.waitStreams(context.Background(), client) }()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	out.invalidate(client)
	select {
	case err := <-errCh:
		if !errors.Is(err, errClientInvalidated) {
			t.Fatalf("waitStreams err = %v, want errClientInvalidated", err)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("waitStreams did not return immediately after invalidate")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waitStreams stuck after invalidate")
	}
	// Already-invalidated client: immediate error, no polling.
	if err := out.waitStreams(context.Background(), client); !errors.Is(err, errClientInvalidated) {
		t.Fatalf("waitStreams on dead client = %v, want errClientInvalidated", err)
	}
}

// A fresh client killed from outside mid-handshake is retryable even
// though it is far younger than staleAfter (the .4 age gate made this a
// hard 20s timeout with no retry).
func TestTsubasaDialOnceExternalInvalidateRetryable(t *testing.T) {
	out, client, _ := fakeTsubasa(t)
	ch := dialAsync(out)
	waitDialing(t, out)
	out.invalidate(client)
	r := recvDial(t, ch)
	if !r.retryable || r.failed != client || !errors.Is(r.err, errClientInvalidated) {
		t.Fatalf("dialOnce = %+v, want retryable invalidated on the same client", r)
	}
}

// CloseIdle (suspend/resume) landing during a fresh handshake must not
// kill the client being built: the resume kick otherwise spends the
// dial's single retry and then kills the replacement too.
func TestTsubasaCloseIdleSparesFreshHandshake(t *testing.T) {
	out, client, cancelled := fakeTsubasa(t)
	ch := dialAsync(out)
	waitDialing(t, out)
	out.CloseIdle()
	if out.client != client || *cancelled {
		t.Fatal("CloseIdle killed a fresh in-flight handshake")
	}
	out.invalidate(client) // unblock the dial
	r := recvDial(t, ch)
	if !r.retryable || !errors.Is(r.err, errClientInvalidated) {
		t.Fatalf("dial after invalidate = %+v", r)
	}
}

// A dial still waiting on an old pre-suspend client is not spared:
// CloseIdle forces it out and the dial gets an immediate retryable
// error so withRetry rebuilds once (the wake-up kick).
func TestTsubasaCloseIdleForcesOldDialingClient(t *testing.T) {
	out, client, cancelled := fakeTsubasa(t)
	out.createdAt = time.Now().Add(-2 * time.Minute)
	ch := dialAsync(out)
	waitDialing(t, out)
	out.CloseIdle()
	if out.client != nil || !*cancelled {
		t.Fatal("CloseIdle did not force-drop the old dialing client")
	}
	r := recvDial(t, ch)
	if !r.retryable || r.failed != client || !errors.Is(r.err, errClientInvalidated) {
		t.Fatalf("dial after CloseIdle = %+v, want retryable invalidated", r)
	}
}

// withRetry must invalidate the client that failed, not whatever is
// current when it runs: a concurrent dial may already have rebuilt.
func TestTsubasaWithRetryDoesNotKillReplacement(t *testing.T) {
	out, client, _ := fakeTsubasa(t)
	replacement := relay.NewPacketClient(newNoopPacketIO(), nil, relay.Config{}, time.Second)
	replacementCancelled := false
	attempts := 0
	err := out.withRetry(context.Background(), func() (bool, *relay.Client, error) {
		attempts++
		if attempts == 1 {
			// Simulate a concurrent dial rebuilding before withRetry
			// gets to invalidate the failed client.
			out.mu.Lock()
			out.client = replacement
			out.cancel = func() { replacementCancelled = true }
			out.createdAt = time.Now()
			out.clientDone = make(chan struct{})
			out.mu.Unlock()
			return true, client, errors.New("dead session")
		}
		return false, replacement, nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("withRetry: err=%v attempts=%d", err, attempts)
	}
	if out.client != replacement || replacementCancelled {
		t.Fatal("withRetry killed the replacement client rebuilt by a concurrent dial")
	}
}

// Many dials failing on the same dead client at once (wake-up herd)
// must collapse into one invalidation and one shared replacement.
func TestTsubasaConcurrentFailureRebuildsOnce(t *testing.T) {
	// Silent UDP endpoint so startLocked's Start goroutine stays in
	// handshake instead of erroring and invalidating mid-test.
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	out, client, _ := fakeTsubasa(t)
	out.option.Port = udp.LocalAddr().(*net.UDPAddr).Port
	var cancels atomic.Int32
	out.cancel = func() { cancels.Add(1) }

	const n = 16
	rebuilt := make([]*relay.Client, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			attempts := 0
			_ = out.withRetry(context.Background(), func() (bool, *relay.Client, error) {
				attempts++
				if attempts == 1 {
					return true, client, errors.New("dead session")
				}
				out.mu.Lock()
				c, err := out.startLocked(context.Background())
				out.mu.Unlock()
				if err != nil {
					return false, nil, err
				}
				rebuilt[i] = c
				return false, c, nil
			})
		}()
	}
	wg.Wait()
	if got := cancels.Load(); got != 1 {
		t.Fatalf("old client cancelled %d times, want exactly 1", got)
	}
	for i, c := range rebuilt {
		if c == nil || c == client {
			t.Fatalf("goroutine %d got no fresh client", i)
		}
		if c != rebuilt[0] {
			t.Fatalf("goroutine %d got a different replacement: rebuild storm", i)
		}
	}
	out.invalidate(nil)
}

func TestPathsAllDead(t *testing.T) {
	cases := []struct {
		name  string
		paths []link.PathStat
		want  bool
	}{
		{"no paths", nil, false},
		{"active alive", []link.PathStat{{Active: true}}, false},
		{"active dead", []link.PathStat{{Active: true, Dead: true}}, true},
		{"one active alive among dead", []link.PathStat{{Active: true, Dead: true}, {Active: true}}, false},
		{"inactive alive does not save", []link.PathStat{{Active: true, Dead: true}, {Dead: false}}, true},
		{"all inactive dead", []link.PathStat{{Dead: true}, {Dead: true}}, true},
		{"all inactive alive", []link.PathStat{{}, {}}, false},
	}
	for _, c := range cases {
		if got := pathsAllDead(c.paths); got != c.want {
			t.Errorf("%s: pathsAllDead=%v want %v", c.name, got, c.want)
		}
	}
}

func TestPrewarmWakeUnreachableBoundedAndSingleFlight(t *testing.T) {
	out, _, _ := fakeTsubasa(t)
	// Unreachable server (127.0.0.1:15300, nothing listening): the
	// pre-dial must respect ctx instead of hanging, and must have
	// dropped the stale cached client via CloseIdle first.
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := out.PrewarmWake(ctx)
	if err == nil {
		t.Fatal("prewarm to unreachable server reported success")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("prewarm ignored ctx budget: %s", elapsed)
	}
	// Single-flight: while one loop holds prewarmMu, another call
	// returns immediately with nil (skip), never a second loop.
	out.prewarmMu.Lock()
	done := make(chan error, 1)
	go func() { done <- out.PrewarmWake(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("concurrent prewarm should skip with nil, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent prewarm blocked instead of skipping")
	}
	out.prewarmMu.Unlock()
	if out.client != nil {
		out.invalidate(nil)
	}
}

func TestParseTsubasaAlso(t *testing.T) {
	cases := []struct {
		entry string
		ip    string
		port  int
	}{
		{"2001:db8::7", "2001:db8::7", 52252},
		{"192.0.2.1", "192.0.2.1", 52252},
		{"192.0.2.1:52253", "192.0.2.1", 52253},
		{"[2001:db8::8]:52254", "2001:db8::8", 52254},
	}
	for _, tc := range cases {
		addr, err := parseTsubasaAlso(tc.entry, 52252)
		if err != nil {
			t.Errorf("%s: %v", tc.entry, err)
			continue
		}
		if addr.IP.String() != tc.ip || addr.Port != tc.port {
			t.Errorf("%s = %v, want %s:%d", tc.entry, addr, tc.ip, tc.port)
		}
	}
	for _, bad := range []string{"", "host.example.com", "192.0.2.1:70000", "192.0.2.1:abc", "[2001:db8::8]"} {
		if _, err := parseTsubasaAlso(bad, 52252); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}
