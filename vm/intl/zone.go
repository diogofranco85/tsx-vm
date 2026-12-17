package intl

import (
	"fmt"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the IANA database in the binary, for hosts without /usr/share/zoneinfo
)

type zone struct {
	loc  *time.Location
	name string // canonical
	utc  bool
}

var (
	zoneMu    sync.Mutex
	zoneCache = map[string]*zone{}
)

// titleZone gives "america/new_york" the case IANA writes it in.
func titleZone(s string) string {
	b := []byte(strings.ToLower(s))
	up := true
	for i, c := range b {
		if up && c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
		up = c == '/' || c == '_' || c == '-'
	}
	return string(b)
}

// The IANA database is the host's, with Go's embedded copy (time/tzdata) as the fallback.

// lookupZone resolves a time zone name: an IANA name (any case) or a UTC
// offset such as "+05:30". The IANA database is public host data, read by
// the Go runtime from the system or the embedded copy; a program picks only
// the name, which must be a plain identifier, never a path.
func lookupZone(name string) (*zone, error) {
	zoneMu.Lock()
	defer zoneMu.Unlock()
	if z, ok := zoneCache[name]; ok {
		return z, nil
	}
	z, err := makeZone(name)
	if err != nil {
		return nil, err
	}
	zoneCache[name] = z
	return z, nil
}

func makeZone(name string) (*zone, error) {
	bad := rangeErr("Invalid time zone specified: %s", name)
	switch strings.ToUpper(name) {
	case "UTC", "GMT", "ETC/UTC", "ETC/GMT", "ETC/UCT", "UCT", "ZULU", "ETC/ZULU", "ETC/UNIVERSAL", "UNIVERSAL":
		return &zone{loc: time.UTC, name: "UTC", utc: true}, nil
	}
	if len(name) > 0 && (name[0] == '+' || name[0] == '-') {
		var h, m int
		s := strings.ReplaceAll(name[1:], ":", "")
		switch len(s) {
		case 2:
			_, err := fmt.Sscanf(s, "%02d", &h)
			if err != nil {
				return nil, bad
			}
		case 4:
			_, err := fmt.Sscanf(s, "%02d%02d", &h, &m)
			if err != nil {
				return nil, bad
			}
		default:
			return nil, bad
		}
		if h > 23 || m > 59 {
			return nil, bad
		}
		off := h*3600 + m*60
		sign := "+"
		if name[0] == '-' {
			off, sign = -off, "-"
		}
		return &zone{loc: time.FixedZone("", off), name: fmt.Sprintf("%s%02d:%02d", sign, h, m)}, nil
	}
	if name == "" || strings.ContainsAny(name, `\.`) || strings.HasPrefix(name, "/") || strings.EqualFold(name, "local") {
		return nil, bad
	}
	for _, try := range []string{name, titleZone(name)} {
		if loc, err := time.LoadLocation(try); err == nil {
			return &zone{loc: loc, name: try}, nil
		}
	}
	return nil, bad
}

// ValidTimeZone reports whether name is a time zone and gives its canonical
// spelling.
func ValidTimeZone(name string) (string, bool) {
	z, err := lookupZone(name)
	if err != nil {
		return "", false
	}
	return z.name, true
}
