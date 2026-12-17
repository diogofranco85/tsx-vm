// Package intl is the engine behind tsv:intl (ECMA-402): locale resolution,
// number and date formatting, plural rules, lists, relative time, collation,
// display names and text segmentation. It knows nothing of the VM; vm/intl.go
// adapts it to the natives of stdlib/modules/intl.tsv.
//
// Locale data (patterns, symbols, names) is generated from the CLDR data of a
// full-ICU Node by gen/gen.js and embedded gzipped (data.json.gz); the code
// here only interprets it. Collation comes from ucol (x/text's tables, compressed);
// normalization, plural rules and language tags from golang.org/x/text.
package intl

//go:generate sh -c "node gen/gen.js | gzip -9n > data.json.gz"
//go:generate sh -c "node gen/gen.js names | gzip -9n > names.json.gz"

import (
	"bytes"
	"compress/gzip"
	_ "embed" // data.json.gz
	"encoding/json"
	"io"
	"sync"
)

//go:embed data.json.gz
var dataGz []byte

// Locale is the data of one supported locale.
type Locale struct {
	Num  Num
	Date Date
	// Rel maps "style/unit/f|p/category" to a pattern with {0}, and
	// "style/unit/a/n" to the phrase numeric:"auto" uses for n.
	Rel map[string]string
	// List maps "type/style" to [two, start, middle, end] separators.
	List map[string][]string
	// DN holds the display names (regions, languages, scripts).
	DN DisplayData
}

// DisplayData are the names of Intl.DisplayNames in one locale.
type DisplayData struct {
	Region, Language, LanguageStd, Script map[string]string
	Pattern                               string // "{0} ({1})"
}

// Num is the number data of a locale. Patterns hold {0} for the number, ¤ for
// the currency and the pattern text around them.
type Num struct {
	Dec, Grp, Minus, Plus, Inf, Nan, Exp, ExpMinus, Pct string
	MinGrp                                              int
	PctPat, CurPat, CurAcc, CurName                     string
	CurAccMinus                                         bool
	Cur                                                 map[string][]string          // code to [symbol, narrow symbol]
	CurDN                                               map[string]string            // code to display name
	Names                                               map[string]map[string]string // code to plural category to name
	Compact                                             map[string][]CompactRow      // short|long, one row per power of ten from 10^3
	Unit                                                map[string]string            // "unit/style/category"
}

// CompactRow is how a power of ten is compacted: divide by 10^Exp (0 when the
// locale does not compact it) and use the pattern of the plural category.
type CompactRow struct {
	Exp  int
	One  string // the pattern of exactly one (French "mille")
	Pats map[string]string
}

// DayPeriods are the flexible day periods of a locale and width: Runs are
// (start minute of the day, name) in order, Fixed the names that only an exact
// time takes (noon, midnight), by minute of the day.
type DayPeriods struct {
	Runs []struct {
		T int
		N string
	}
	Fixed map[string]string
}

// Date is the calendar data of a locale (Gregorian).
type Date struct {
	Hc                   string
	H12                  string
	Am, Pm               string
	EraBefore            bool
	EraSep               string
	Months, MonthsS      map[string][]string
	Days, DaysS          map[string][]string
	Eras                 map[string][]string
	Date, Time           map[string]string
	DateStyle, TimeStyle map[string]string
	GlueStyle, Glue      map[string]string
	UTC                  []string
	DayPeriod            map[string]DayPeriods // narrow|short|long
	Range                string
	Gmt                  map[string]string
}

type database struct {
	CDigits   map[string]int
	TimeZones []string
	Locales   map[string]*Locale
}

var (
	dbOnce sync.Once
	db     database
)

// load decodes the embedded data on first use.
func load() *database {
	dbOnce.Do(func() {
		zr, err := gzip.NewReader(bytes.NewReader(dataGz))
		if err != nil {
			panic("intl: bad embedded data: " + err.Error())
		}
		raw, err := io.ReadAll(zr)
		if err != nil {
			panic("intl: bad embedded data: " + err.Error())
		}
		if err := json.Unmarshal(raw, &db); err != nil {
			panic("intl: bad embedded data: " + err.Error())
		}
	})
	return &db
}

// DataLocale returns the data for a data key ("en", "pt-PT"...).
func DataLocale(key string) *Locale { return load().Locales[key] }

// CurrencyDigits is the default number of fraction digits of a currency.
func CurrencyDigits(code string) int {
	if d, ok := load().CDigits[code]; ok {
		return d
	}
	return 2
}
