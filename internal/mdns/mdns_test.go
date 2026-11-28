package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/airiclenz/apogee/internal/testtime"
)

// cacheFlushIN is class IN with the mDNS cache-flush bit set, as real responders send it.
const cacheFlushIN = dnsmessage.Class(0x8001)

// record is one address record a fake responder puts in its answer section.
type record struct {
	name string
	addr netip.Addr
}

// replyFunc builds the packets a fake responder sends back for one received query. It runs on
// the responder's goroutine, so it reports failure by error, never through t.Fatal.
type replyFunc func(query []byte) ([][]byte, error)

// startResponder runs a loopback UDP responder that answers every query with reply's packets,
// and returns its address. A reply error fails the test and stops the responder. The socket
// closes when the test ends.
func startResponder(t *testing.T, reply replyFunc) netip.AddrPort {
	t.Helper()
	dest, _ := startCountingResponder(t, 0, reply)
	return dest
}

// startCountingResponder is startResponder that ignores the first drop queries it receives,
// answering every later one with reply's packets, and counts every query it receives, dropped
// or answered, in the counter it returns.
func startCountingResponder(t *testing.T, drop int, reply replyFunc) (netip.AddrPort, *atomic.Int64) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	queries := new(atomic.Int64)
	go func() {
		buf := make([]byte, maxPacketSize)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if queries.Add(1) <= int64(drop) {
				continue
			}
			packets, err := reply(slices.Clone(buf[:n]))
			if err != nil {
				t.Errorf("fake responder: %v", err)
				return
			}
			for _, packet := range packets {
				if _, err := conn.WriteToUDPAddrPort(packet, from); err != nil {
					return
				}
			}
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort(), queries
}

// testRetransmits are retransmit offsets short enough that a test spends little time on them;
// their spacing is the claim, so they never scale.
var testRetransmits = []time.Duration{testtime.Fixed(20 * time.Millisecond), testtime.Fixed(60 * time.Millisecond)}

// answering replies with one response carrying records in its answer section.
func answering(records ...record) replyFunc {
	return func([]byte) ([][]byte, error) {
		packet, err := buildResponse(records)
		if err != nil {
			return nil, err
		}
		return [][]byte{packet}, nil
	}
}

// buildResponse encodes an mDNS response whose answer section holds records.
func buildResponse(records []record) ([]byte, error) {
	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true, Authoritative: true})
	if err := builder.StartAnswers(); err != nil {
		return nil, fmt.Errorf("start answers: %w", err)
	}
	for _, rec := range records {
		header := dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(rec.name), Class: cacheFlushIN, TTL: 120}
		var err error
		if rec.addr.Is4() {
			err = builder.AResource(header, dnsmessage.AResource{A: rec.addr.As4()})
		} else {
			err = builder.AAAAResource(header, dnsmessage.AAAAResource{AAAA: rec.addr.As16()})
		}
		if err != nil {
			return nil, fmt.Errorf("add record: %w", err)
		}
	}
	packet, err := builder.Finish()
	if err != nil {
		return nil, fmt.Errorf("finish response: %w", err)
	}
	return packet, nil
}

func TestLookupReturnsAnnouncedAddresses(t *testing.T) {
	t.Parallel()
	v4 := netip.MustParseAddr("192.168.1.42")
	v6 := netip.MustParseAddr("fe80::1")
	tests := []struct {
		name  string
		host  string
		reply replyFunc
		want  []netip.Addr
	}{
		{
			name:  "A answer",
			host:  "apollo-ii.local",
			reply: answering(record{"apollo-ii.local.", v4}),
			want:  []netip.Addr{v4},
		},
		{
			name:  "AAAA answer only",
			host:  "apollo-ii.local",
			reply: answering(record{"apollo-ii.local.", v6}),
			want:  []netip.Addr{v6},
		},
		{
			name:  "A and AAAA answers",
			host:  "apollo-ii.local.",
			reply: answering(record{"apollo-ii.local.", v4}, record{"apollo-ii.local.", v6}),
			want:  []netip.Addr{v4, v6},
		},
		{
			name:  "name matched case-insensitively",
			host:  "Apollo-II.local",
			reply: answering(record{"APOLLO-ii.LOCAL.", v4}),
			want:  []netip.Addr{v4},
		},
		{
			name: "malformed packet then valid answer",
			host: "apollo-ii.local",
			reply: func([]byte) ([][]byte, error) {
				valid, err := buildResponse([]record{{"apollo-ii.local.", v4}})
				if err != nil {
					return nil, err
				}
				truncated := valid[:len(valid)-3]
				return [][]byte{{0xff, 0x00, 0x13}, truncated, valid}, nil
			},
			want: []netip.Addr{v4},
		},
		{
			name: "other name's answer skipped for the matching one",
			host: "apollo-ii.local",
			reply: func([]byte) ([][]byte, error) {
				other, err := buildResponse([]record{{"gemini.local.", netip.MustParseAddr("10.0.0.9")}})
				if err != nil {
					return nil, err
				}
				mixed, err := buildResponse([]record{{"gemini.local.", v6}, {"apollo-ii.local.", v4}})
				if err != nil {
					return nil, err
				}
				return [][]byte{other, mixed}, nil
			},
			want: []netip.Addr{v4},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := resolver{dest: startResponder(t, tt.reply), timeout: 5 * time.Second}
			got, err := r.lookup(t.Context(), tt.host)
			if err != nil {
				t.Fatalf("lookup: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("addresses = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLookupAsksForAAndAAAA(t *testing.T) {
	t.Parallel()
	questions := make(chan []dnsmessage.Question, 1)
	dest := startResponder(t, func(query []byte) ([][]byte, error) {
		var msg dnsmessage.Message
		if err := msg.Unpack(query); err != nil {
			return nil, fmt.Errorf("unpack query: %w", err)
		}
		questions <- msg.Questions
		return answering(record{"apollo-ii.local.", netip.MustParseAddr("192.168.1.42")})(query)
	})
	r := resolver{dest: dest, timeout: 5 * time.Second}
	if _, err := r.lookup(t.Context(), "Apollo-II.local"); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	got := <-questions
	want := []dnsmessage.Question{
		{Name: dnsmessage.MustNewName("Apollo-II.local."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
		{Name: dnsmessage.MustNewName("Apollo-II.local."), Type: dnsmessage.TypeAAAA, Class: dnsmessage.ClassINET},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("questions = %v, want %v", got, want)
	}
}

func TestDefaultResolverRetransmitsInsideThreeSeconds(t *testing.T) {
	t.Parallel()
	if defaultResolver.timeout != 3*time.Second {
		t.Fatalf("timeout = %v, want 3s", defaultResolver.timeout)
	}
	want := []time.Duration{250 * time.Millisecond, 750 * time.Millisecond}
	if !slices.Equal(defaultResolver.retransmits, want) {
		t.Fatalf("retransmits = %v, want %v", defaultResolver.retransmits, want)
	}
}

func TestLookupAnswersOnARetransmit(t *testing.T) {
	t.Parallel()
	v4 := netip.MustParseAddr("192.168.1.42")
	for _, drop := range []int{1, 2} {
		t.Run(fmt.Sprintf("first %d dropped", drop), func(t *testing.T) {
			t.Parallel()
			dest, queries := startCountingResponder(t, drop, answering(record{"apollo-ii.local.", v4}))
			r := resolver{dest: dest, timeout: testtime.Budget(5 * time.Second), retransmits: testRetransmits}
			got, err := r.lookup(t.Context(), "apollo-ii.local")
			if err != nil {
				t.Fatalf("lookup: %v", err)
			}
			if !slices.Equal(got, []netip.Addr{v4}) {
				t.Fatalf("addresses = %v, want [%v]", got, v4)
			}
			if n := queries.Load(); n <= int64(drop) {
				t.Fatalf("responder saw %d queries, want more than the %d it dropped", n, drop)
			}
		})
	}
}

func TestLookupTimesOutWithoutMatchingAnswer(t *testing.T) {
	t.Parallel()
	dest, queries := startCountingResponder(t, 0, answering(record{"gemini.local.", netip.MustParseAddr("10.0.0.9")}))
	// The timeout is meant to expire, but it is also the room the two retransmits need to leave
	// before the lookup gives up, so it scales with the box.
	r := resolver{dest: dest, timeout: testtime.Budget(time.Second), retransmits: testRetransmits}
	got, err := r.lookup(t.Context(), "apollo-ii.local")
	if !errors.Is(err, errNoAnswer) {
		t.Fatalf("err = %v, want errNoAnswer", err)
	}
	if got != nil {
		t.Fatalf("addresses = %v, want none", got)
	}
	// The sends all left before lookup returned; the responder may still be reading them.
	testtime.Eventually(t, testtime.Budget(5*time.Second), func() bool { return queries.Load() == 3 },
		"the responder to count the query and its two retransmits")
}

func TestLookupWithoutRetransmitsSendsOneQuery(t *testing.T) {
	t.Parallel()
	dest, queries := startCountingResponder(t, 0, func([]byte) ([][]byte, error) { return nil, nil })
	// Long enough that the default offsets, were they used, would both have fired.
	r := resolver{dest: dest, timeout: testtime.Fixed(time.Second)}
	if _, err := r.lookup(t.Context(), "apollo-ii.local"); !errors.Is(err, errNoAnswer) {
		t.Fatalf("err = %v, want errNoAnswer", err)
	}
	testtime.Eventually(t, testtime.Budget(5*time.Second), func() bool { return queries.Load() >= 1 },
		"the responder to count the query")
	// Every send left before lookup returned, so a second query would be on loopback by now.
	time.Sleep(testtime.Fixed(100 * time.Millisecond))
	if n := queries.Load(); n != 1 {
		t.Fatalf("responder saw %d queries, want 1", n)
	}
}

func TestLookupReturnsPromptlyWhenContextCancelled(t *testing.T) {
	t.Parallel()
	silent := startResponder(t, func([]byte) ([][]byte, error) { return nil, nil })
	r := resolver{dest: silent, timeout: time.Minute, retransmits: defaultRetransmits}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(testtime.Fixed(50*time.Millisecond), cancel)
	start := time.Now()
	_, err := r.lookup(ctx, "apollo-ii.local")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("lookup took %v after cancel, want prompt return", elapsed)
	}
}

func TestLookupHonoursEarlierContextDeadline(t *testing.T) {
	t.Parallel()
	silent := startResponder(t, func([]byte) ([][]byte, error) { return nil, nil })
	r := resolver{dest: silent, timeout: time.Minute}
	ctx, cancel := context.WithTimeout(t.Context(), testtime.Fixed(100*time.Millisecond))
	defer cancel()
	_, err := r.lookup(ctx, "apollo-ii.local")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestLookupRefusesEmptyHost(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"", "."} {
		if _, err := Lookup(t.Context(), host); err == nil {
			t.Fatalf("Lookup(%q) returned no error", host)
		}
	}
}
