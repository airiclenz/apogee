package mdns

import (
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// fuzzFQDN is the name every fuzzed reply is parsed for.
const fuzzFQDN = "printer.local."

// FuzzParseReply feeds arbitrary datagrams to parseReply for one fixed name and holds it to what
// a lookup may believe of a packet whatever a responder on the link sent:
//
//   - nothing panics out of it;
//   - only a Response packet yields addresses;
//   - every address it returns, in order, is an A or AAAA record of the answer or additional
//     section whose class, cache-flush bit cleared, is IN and whose name equals the asked name
//     ignoring case.
//
// The oracle walks the same packet record by record, keeping every such record; it reads past a
// matching record whose body parseReply refuses, so its list is never shorter than the walk
// parseReply makes and parseReply's answer must be a subsequence of it.
//
// The seed corpus under testdata/fuzz/FuzzParseReply/ is replies this package's tests build: A
// and AAAA answers, the cache-flush class, other names, other classes, records riding in the
// additional section, a query, and a packet cut short.
func FuzzParseReply(f *testing.F) {
	f.Fuzz(func(t *testing.T, packet []byte) {
		got := parseReply(packet, fuzzFQDN)

		if len(got) == 0 {
			return
		}
		var parser dnsmessage.Parser
		if header, err := parser.Start(packet); err != nil || !header.Response {
			t.Fatalf("parseReply returned %v from a packet that is not a parseable Response (err %v)", got, err)
		}
		want := matchingAddrs(&parser)
		next := 0
		for _, addr := range got {
			for next < len(want) && want[next] != addr {
				next++
			}
			if next == len(want) {
				t.Fatalf("parseReply returned %v; %v is not, in order, among the matching records %v", got, addr, want)
			}
			next++
		}
	})
}

// matchingAddrs walks the answer and additional sections of a packet whose header parser has
// already read, and returns, in order, the address of every A or AAAA record of class IN (the
// mDNS cache-flush bit cleared) named fuzzFQDN ignoring case. A record whose body does not parse
// is stepped over by its length.
func matchingAddrs(parser *dnsmessage.Parser) []netip.Addr {
	if err := parser.SkipAllQuestions(); err != nil {
		return nil
	}
	addrs := walkSection(parser, parser.AnswerHeader, parser.SkipAnswer, nil)
	if err := parser.SkipAllAuthorities(); err != nil {
		return addrs
	}
	return walkSection(parser, parser.AdditionalHeader, parser.SkipAdditional, addrs)
}

// walkSection appends to addrs the address of every wanted A or AAAA record of one section, read
// through that section's header reader and skipper. It ends where a header does not parse or a
// record cannot be stepped over.
func walkSection(
	parser *dnsmessage.Parser,
	next func() (dnsmessage.ResourceHeader, error),
	skip func() error,
	addrs []netip.Addr,
) []netip.Addr {
	for {
		header, err := next()
		if err != nil {
			return addrs
		}
		var addr netip.Addr
		switch header.Type {
		case dnsmessage.TypeA:
			if record, err := parser.AResource(); err == nil {
				addr = netip.AddrFrom4(record.A)
			}
		case dnsmessage.TypeAAAA:
			if record, err := parser.AAAAResource(); err == nil {
				addr = netip.AddrFrom16(record.AAAA)
			}
		}
		if !addr.IsValid() {
			if err := skip(); err != nil {
				return addrs
			}
			continue
		}
		if wanted(header) {
			addrs = append(addrs, addr)
		}
	}
}

// wanted reports whether a record header is class IN, cache-flush bit cleared, and names
// fuzzFQDN ignoring case.
func wanted(header dnsmessage.ResourceHeader) bool {
	return header.Class&0x7fff == dnsmessage.ClassINET && strings.EqualFold(header.Name.String(), fuzzFQDN)
}
