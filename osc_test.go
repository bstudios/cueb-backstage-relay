package main

import (
	"reflect"
	"testing"
)

func TestOSCRoundTrip(t *testing.T) {
	pkt := EncodeOSC("/relay/page/set", 42, "hello", float32(1.5), true, false)
	msgs, err := ParseOSC(pkt)
	if err != nil {
		t.Fatal(err)
	}
	want := []OSCMessage{{Address: "/relay/page/set", Args: []any{int64(42), "hello", float64(1.5), true, false}}}
	if !reflect.DeepEqual(msgs, want) {
		t.Fatalf("got %#v", msgs)
	}
}

func TestOSCNoTypeTags(t *testing.T) {
	msgs, err := ParseOSC([]byte("/relay/page/next\x00\x00\x00\x00"))
	if err != nil || len(msgs) != 1 || msgs[0].Address != "/relay/page/next" || len(msgs[0].Args) != 0 {
		t.Fatalf("got %#v, %v", msgs, err)
	}
}

func TestOSCBundle(t *testing.T) {
	a := EncodeOSC("/relay/page/set", 7)
	b := EncodeOSC("/relay/message", "Hi")
	pkt := []byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01")
	for _, m := range [][]byte{a, b} {
		pkt = append(pkt, 0, 0, 0, byte(len(m)))
		pkt = append(pkt, m...)
	}
	msgs, err := ParseOSC(pkt)
	if err != nil || len(msgs) != 2 || msgs[1].Args[0] != "Hi" {
		t.Fatalf("got %#v, %v", msgs, err)
	}
}

func TestOSCMalformed(t *testing.T) {
	for _, pkt := range [][]byte{
		nil, {}, []byte("x"), []byte("/a"), []byte("nope\x00\x00\x00\x00"),
		[]byte("/a\x00\x00,i\x00\x00\x00\x01"),                                  // truncated int
		[]byte("/a\x00\x00,s\x00\x00abc"),                                       // unterminated string
		[]byte("/a\x00\x00,b\x00\x00\xff\xff\xff\xff"),                          // blob with absurd size
		[]byte("/a\x00\x00,b\x00\x00\x7f\xff\xff\xfe"),                          // blob size that overflows padding
		[]byte("/a\x00\x00,z\x00\x00"),                                          // unknown tag
		[]byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x09/a"), // bundle element overruns
	} {
		if _, err := ParseOSC(pkt); err == nil {
			t.Errorf("expected an error for %q", pkt)
		}
	}
}

func TestArgCoercion(t *testing.T) {
	for _, c := range []struct {
		in   any
		want int
		ok   bool
	}{{int64(5), 5, true}, {float64(5.4), 5, true}, {"12", 12, true}, {" 12.0 ", 12, true}, {"x", 0, false}, {nil, 0, false}} {
		got, ok := argInt([]any{c.in}, 0)
		if got != c.want || ok != c.ok {
			t.Errorf("argInt(%#v) = %d, %v", c.in, got, ok)
		}
	}
	if _, ok := argInt(nil, 0); ok {
		t.Error("argInt on missing arg should fail")
	}
}

// FuzzParseOSC checks that no input can crash the parser.
func FuzzParseOSC(f *testing.F) {
	f.Add(EncodeOSC("/relay/page/set", 42))
	f.Add(EncodeOSC("/relay/message", "Beginners", 30))
	f.Add([]byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x10/a\x00\x00,b\x00\x00\x00\x00\x00\x04abcd"))
	f.Fuzz(func(t *testing.T, b []byte) {
		msgs, err := ParseOSC(b)
		if err == nil {
			app := NewApp("", 0, func(string, ...any) {})
			defer app.Close()
			for _, m := range msgs {
				app.Apply(m.Address, m.Args)
			}
		}
	})
}
