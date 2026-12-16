package rows

import (
	"errors"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// appendCanonicalBigInt appends the canonical decimal text of a bigint column value: no leading zeros, "0" for the empty
// string and for any spelling of zero (never "-0"). It rejects what [CheckBigInt] rejects and does not allocate.
func appendCanonicalBigInt(dst []byte, s string, signed bool, bits uint16) ([]byte, error) {
	if err := CheckBigInt(s, signed, bits); err != nil {
		return dst, err
	}

	negative := strings.HasPrefix(s, "-")
	digits := strings.TrimLeft(strings.TrimPrefix(s, "-"), "0")
	if digits == "" {
		return append(dst, '0'), nil
	}

	if negative {
		dst = append(dst, '-')
	}
	return append(dst, digits...), nil
}

// appendCanonicalDecimal appends the canonical text of a decimal column value, see [DecimalMode]. Zero is never negative.
// It rejects what [CheckDecimal] rejects and does not allocate.
func appendCanonicalDecimal(dst []byte, s string, bits uint16, scale int32, mode DecimalMode) ([]byte, error) {
	if err := CheckDecimal(s, bits, scale); err != nil {
		return dst, err
	}

	negative := strings.HasPrefix(s, "-")
	whole, fraction, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")

	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}

	padding := 0
	if mode == DecimalModePadScale {
		if padding = int(scale) - len(fraction); padding < 0 {
			padding = 0
		}
	} else {
		fraction = strings.TrimRight(fraction, "0")
	}

	if negative && (whole != "0" || strings.Trim(fraction, "0") != "") {
		dst = append(dst, '-')
	}
	dst = append(dst, whole...)

	if len(fraction)+padding > 0 {
		dst = append(dst, '.')
		dst = append(dst, fraction...)
		for range padding {
			dst = append(dst, '0')
		}
	}
	return dst, nil
}

const (
	minTimestampSeconds = -62135596800 // 0001-01-01T00:00:00Z
	maxTimestampSeconds = 253402300799 // 9999-12-31T23:59:59Z
)

var errTimestampRange = errors.New("timestamp out of range, expected 0001-01-01T00:00:00Z to 9999-12-31T23:59:59.999999999Z")

func checkTimestamp(seconds, nanos int64) error {
	if seconds < minTimestampSeconds || seconds > maxTimestampSeconds || nanos < 0 || nanos > 999_999_999 {
		return errTimestampRange
	}
	return nil
}

// appendTimestampRFC3339Nano appends the UTC time with the shortest fraction (time.RFC3339Nano).
func appendTimestampRFC3339Nano(dst []byte, seconds, nanos int64) ([]byte, error) {
	if err := checkTimestamp(seconds, nanos); err != nil {
		return dst, err
	}
	return time.Unix(seconds, nanos).UTC().AppendFormat(dst, time.RFC3339Nano), nil
}

// appendTimestampProto appends the protobuf JSON form: the fraction has 0, 3, 6 or 9 digits.
func appendTimestampProto(dst []byte, seconds, nanos int64) ([]byte, error) {
	if err := checkTimestamp(seconds, nanos); err != nil {
		return dst, err
	}

	t := time.Unix(seconds, nanos).UTC()
	switch {
	case nanos == 0:
		return t.AppendFormat(dst, "2006-01-02T15:04:05Z"), nil
	case nanos%1_000_000 == 0:
		return t.AppendFormat(dst, "2006-01-02T15:04:05.000Z"), nil
	case nanos%1_000 == 0:
		return t.AppendFormat(dst, "2006-01-02T15:04:05.000000Z"), nil
	default:
		return t.AppendFormat(dst, "2006-01-02T15:04:05.000000000Z"), nil
	}
}

// timestampParts reads seconds and nanos of a google.protobuf.Timestamp message through its own descriptor, which is
// safe for every message implementation and, unlike a Range, allocates nothing.
func timestampParts(m protoreflect.Message) (seconds, nanos int64) {
	fields := m.Descriptor().Fields()
	return m.Get(fields.ByNumber(1)).Int(), m.Get(fields.ByNumber(2)).Int()
}
