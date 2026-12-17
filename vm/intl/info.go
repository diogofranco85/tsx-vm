package intl

import (
	"bytes"
	"compress/gzip"
	_ "embed" // info.json.gz
	"encoding/json"
	"io"
	"slices"
	"sync"

	"golang.org/x/text/language"
)

//go:generate sh -c "node gen/info.js | gzip -9n > info.json.gz"

//go:embed info.json.gz
var infoGz []byte

type regionInfo struct {
	Cal []string `json:"cal"`
	TZ  []string `json:"tz"`
	FD  int      `json:"fd"`
	WE  []int    `json:"we"`
	HC  string   `json:"hc"`
	NU  string   `json:"nu"`
}

type langInfo struct {
	CO []string `json:"co"`
	HC string   `json:"hc"`
	NU string   `json:"nu"`
}

var info struct {
	Regions    map[string]regionInfo `json:"regions"`
	Langs      map[string]langInfo   `json:"langs"`
	CollScript map[string][]string   `json:"collScript"`
	Pairs      map[string][2]string  `json:"pairs"`
	RTL        []string              `json:"rtl"`
}

var infoOnce sync.Once

func loadInfo() {
	infoOnce.Do(func() {
		zr, err := gzip.NewReader(bytes.NewReader(infoGz))
		if err == nil {
			var raw []byte
			if raw, err = io.ReadAll(zr); err == nil {
				err = json.Unmarshal(raw, &info)
			}
		}
		if err != nil {
			panic("intl: bad embedded info: " + err.Error())
		}
	})
}

// LocaleInfo answers Intl.Locale's get* helpers for a tag. key is "calendars",
// "collations", "hourCycles", "numberingSystems", "timeZones", "textInfo" (the
// direction) or "weekInfo" (first day, then the weekend days). A `-u-` keyword
// (ca, co, hc, nu) wins. timeZones needs an explicit region; without one the
// answer is nil (Node's undefined).
func LocaleInfo(tag, key string) ([]string, error) {
	loadInfo()
	t, err := parseTag(tag)
	if err != nil {
		return nil, err
	}
	ext := unicodeExt(t)
	full := likely(t)
	b, _ := full.Base()
	sc, _ := full.Script()
	rg, _ := full.Region()
	lang, script, region := b.String(), sc.String(), rg.String()
	explicit := ""
	if r, c := t.Region(); c == language.Exact {
		explicit = r.String()
	}
	li, known := info.Langs[lang]
	reg, ok := info.Regions[region]
	if !known || !ok {
		// an unknown language answers as the world region does
		li, reg = langInfo{CO: []string{"emoji", "eor"}, HC: "h23", NU: "latn"}, info.Regions["001"]
	}
	hc, nu := li.HC, li.NU
	if s, c := t.Script(); c == language.Exact && explicit == "" && s.String() != "" {
		hc = reg.HC // zh-Hant is Taiwan's 12-hour clock, as ICU maximizes it
	}
	if explicit != "" {
		hc, nu = reg.HC, reg.NU
		if p, ok := info.Pairs[lang+"-"+explicit]; ok {
			hc, nu = p[0], p[1]
		}
	}
	switch key {
	case "calendars":
		if v := ext["ca"]; v != "" {
			return []string{v}, nil
		}
		return reg.Cal, nil
	case "collations":
		if v := ext["co"]; v != "" {
			return []string{v}, nil
		}
		if co, ok := info.CollScript[lang+"-"+script]; ok && (explicit == "" || explicit == region) {
			return co, nil
		}
		return li.CO, nil
	case "hourCycles":
		if v := ext["hc"]; v != "" {
			return []string{v}, nil
		}
		return []string{hc}, nil
	case "numberingSystems":
		if v := ext["nu"]; v != "" {
			return []string{v}, nil
		}
		return []string{nu}, nil
	case "timeZones":
		if explicit == "" {
			return nil, nil
		}
		return reg.TZ, nil
	case "textInfo":
		if slices.Contains(info.RTL, script) {
			return []string{"rtl"}, nil
		}
		return []string{"ltr"}, nil
	case "weekInfo":
		fd := reg.FD
		if i := slices.Index([]string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}, ext["fw"]); i >= 0 {
			fd = i + 1
		}
		out := []string{itoa(fd)}
		for _, d := range reg.WE {
			out = append(out, itoa(d))
		}
		return out, nil
	}
	return nil, rangeErr("Invalid locale info key: %s", key)
}
