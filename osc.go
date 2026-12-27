package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// OSCMessage is one decoded Open Sound Control message.
// Args hold int64, float64, string, bool, nil or []byte values.
type OSCMessage struct {
	Address string
	Args    []any
}

const (
	oscMaxDepth    = 8
	oscMaxMessages = 64
)

var errOSCTruncated = errors.New("osc: truncated packet")

// ParseOSC decodes a UDP datagram holding one OSC message or a bundle.
// It never panics on malformed input.
func ParseOSC(b []byte) ([]OSCMessage, error) {
	var out []OSCMessage
	if err := parseOSCPacket(b, 0, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseOSCPacket(b []byte, depth int, out *[]OSCMessage) error {
	if depth > oscMaxDepth {
		return errors.New("osc: bundles nested too deeply")
	}
	if len(b) >= 16 && string(b[:8]) == "#bundle\x00" {
		rest := b[16:] // skip "#bundle\0" and the 8-byte time tag
		for len(rest) > 0 {
			if len(rest) < 4 {
				return errOSCTruncated
			}
			n := int(binary.BigEndian.Uint32(rest))
			rest = rest[4:]
			if n < 0 || n > len(rest) {
				return errOSCTruncated
			}
			if err := parseOSCPacket(rest[:n], depth+1, out); err != nil {
				return err
			}
			rest = rest[n:]
		}
		return nil
	}
	if len(*out) >= oscMaxMessages {
		return errors.New("osc: too many messages in one packet")
	}
	addr, rest, err := oscString(b)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(addr, "/") {
		return errors.New("osc: address does not start with /")
	}
	msg := OSCMessage{Address: addr}
	if len(rest) == 0 { // no type tag string: a message without arguments
		*out = append(*out, msg)
		return nil
	}
	tags, rest, err := oscString(rest)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(tags, ",") {
		return errors.New("osc: type tags do not start with a comma")
	}
	for _, t := range tags[1:] {
		switch t {
		case 'i', 'c':
			if len(rest) < 4 {
				return errOSCTruncated
			}
			msg.Args = append(msg.Args, int64(int32(binary.BigEndian.Uint32(rest))))
			rest = rest[4:]
		case 'f':
			if len(rest) < 4 {
				return errOSCTruncated
			}
			msg.Args = append(msg.Args, float64(math.Float32frombits(binary.BigEndian.Uint32(rest))))
			rest = rest[4:]
		case 'h':
			if len(rest) < 8 {
				return errOSCTruncated
			}
			msg.Args = append(msg.Args, int64(binary.BigEndian.Uint64(rest)))
			rest = rest[8:]
		case 'd':
			if len(rest) < 8 {
				return errOSCTruncated
			}
			msg.Args = append(msg.Args, math.Float64frombits(binary.BigEndian.Uint64(rest)))
			rest = rest[8:]
		case 's', 'S':
			var s string
			s, rest, err = oscString(rest)
			if err != nil {
				return err
			}
			msg.Args = append(msg.Args, s)
		case 'b':
			if len(rest) < 4 {
				return errOSCTruncated
			}
			n := int(binary.BigEndian.Uint32(rest))
			rest = rest[4:]
			padded := (n + 3) &^ 3
			if n < 0 || padded < n || padded > len(rest) {
				return errOSCTruncated
			}
			msg.Args = append(msg.Args, append([]byte(nil), rest[:n]...))
			rest = rest[padded:]
		case 't':
			if len(rest) < 8 {
				return errOSCTruncated
			}
			rest = rest[8:]
		case 'r', 'm':
			if len(rest) < 4 {
				return errOSCTruncated
			}
			rest = rest[4:]
		case 'T':
			msg.Args = append(msg.Args, true)
		case 'F':
			msg.Args = append(msg.Args, false)
		case 'N', 'I':
			msg.Args = append(msg.Args, nil)
		case '[', ']':
			// arrays are flattened
		default:
			return fmt.Errorf("osc: unsupported type tag %q", t)
		}
	}
	*out = append(*out, msg)
	return nil
}

// oscString reads a NUL-terminated string padded to a multiple of four bytes.
func oscString(b []byte) (string, []byte, error) {
	for i, c := range b {
		if c == 0 {
			next := (i + 4) &^ 3
			if next > len(b) {
				return "", nil, errOSCTruncated
			}
			return string(b[:i]), b[next:], nil
		}
	}
	return "", nil, errOSCTruncated
}

// EncodeOSC builds a single OSC message. Supported argument types are
// int, int32, int64, float32, float64, string and bool.
func EncodeOSC(addr string, args ...any) []byte {
	pad := func(b []byte) []byte {
		b = append(b, 0)
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
		return b
	}
	out := pad([]byte(addr))
	tags := []byte{','}
	var data []byte
	for _, a := range args {
		switch v := a.(type) {
		case int:
			tags = append(tags, 'i')
			data = binary.BigEndian.AppendUint32(data, uint32(int32(v)))
		case int32:
			tags = append(tags, 'i')
			data = binary.BigEndian.AppendUint32(data, uint32(v))
		case int64:
			tags = append(tags, 'i')
			data = binary.BigEndian.AppendUint32(data, uint32(int32(v)))
		case float32:
			tags = append(tags, 'f')
			data = binary.BigEndian.AppendUint32(data, math.Float32bits(v))
		case float64:
			tags = append(tags, 'f')
			data = binary.BigEndian.AppendUint32(data, math.Float32bits(float32(v)))
		case bool:
			if v {
				tags = append(tags, 'T')
			} else {
				tags = append(tags, 'F')
			}
		case string:
			tags = append(tags, 's')
			data = append(data, pad([]byte(v))...)
		default:
			tags = append(tags, 's')
			data = append(data, pad([]byte(fmt.Sprint(v)))...)
		}
	}
	out = append(out, pad(tags)...)
	return append(out, data...)
}

// argInt reads argument i as a whole number, accepting ints, floats and
// numeric strings (QLab may send any of these depending on how a cue is typed).
func argInt(args []any, i int) (int, bool) {
	if i >= len(args) {
		return 0, false
	}
	switch v := args[i].(type) {
	case int64:
		return clampInt64(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return clampInt64(int64(math.Round(math.Max(-1e9, math.Min(1e9, v))))), true
	case string:
		s := strings.TrimSpace(v)
		if n, err := strconv.Atoi(s); err == nil {
			return clampInt64(int64(n)), true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return clampInt64(int64(math.Round(math.Max(-1e9, math.Min(1e9, f))))), true
		}
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

func clampInt64(v int64) int {
	if v > 1e9 {
		return 1e9
	}
	if v < -1e9 {
		return -1e9
	}
	return int(v)
}

// argString reads argument i as text.
func argString(args []any, i int) (string, bool) {
	if i >= len(args) {
		return "", false
	}
	switch v := args[i].(type) {
	case string:
		return v, true
	case int64:
		return strconv.FormatInt(v, 10), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}
