// Copyright 2012 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ucol

import (
	"golang.org/x/text/language"
)

// Collator compares strings by the UCA with the CLDR tailoring of a locale
// (the Compare path of golang.org/x/text/collate, unchanged).
type Collator struct {
	ignore    [NumLevels]bool
	caseLevel bool
	backwards bool
	numeric   bool
	t         Weighter
	_iter     [2]iter
}

// Option changes how strings compare (Loose and IgnoreCase act at strength
// level 1 and 2; Numeric orders runs of digits by value).
type Option int

const (
	// IgnoreCase ignores the tertiary difference (case, width).
	IgnoreCase Option = iota
	// Loose ignores diacritics and case.
	Loose
	// Numeric compares digit runs by value.
	Numeric
)

// New is the collator of a language tag; the tag's -u- keywords kb, kc, kn and ks apply.
func New(t language.Tag, o ...Option) *Collator {
	c := &Collator{t: tableFor(t)}
	c.ignore[Quaternary], c.ignore[Identity] = true, true
	c.caseLevel = ldmlBool(t, false, "kc")
	c.backwards = ldmlBool(t, false, "kb")
	c.numeric = ldmlBool(t, false, "kn")
	switch t.TypeForKey("ks") {
	case "level1":
		c.ignore[Secondary], c.ignore[Tertiary] = true, true
	case "level2":
		c.ignore[Tertiary] = true
	}
	for _, x := range o {
		switch x {
		case Loose:
			c.ignore[Secondary] = true
			fallthrough
		case IgnoreCase:
			c.ignore[Tertiary] = true
			c.caseLevel = false
		case Numeric:
			c.numeric = true
		}
	}
	if c.numeric {
		c.t = NewNumericWeighter(c.t)
	}
	c._iter[0].init(c)
	c._iter[1].init(c)
	return c
}

func ldmlBool(t language.Tag, old bool, key string) bool {
	switch t.TypeForKey(key) {
	case "true":
		return true
	case "false":
		return false
	}
	return old
}

// CompareString is -1, 0 or 1 (a tie falls back to the code points).
func (c *Collator) CompareString(a, b string) int {
	c._iter[0].SetInputString(a)
	c._iter[1].SetInputString(b)
	if res := c.compare(); res != 0 {
		return res
	}
	if !c.ignore[Identity] {
		if a < b {
			return -1
		} else if a > b {
			return 1
		}
	}
	return 0
}

type iter struct {
	wa [512]Elem
	Iter
	pce int
}

func (i *iter) init(c *Collator) {
	i.Weighter = c.t
	i.Elems = i.wa[:0]
}

func (i *iter) nextPrimary() int {
	for {
		for ; i.pce < i.N; i.pce++ {
			if v := i.Elems[i.pce].Primary(); v != 0 {
				i.pce++
				return v
			}
		}
		if !i.Next() {
			return 0
		}
	}
}

func (i *iter) nextSecondary() int {
	for ; i.pce < len(i.Elems); i.pce++ {
		if v := i.Elems[i.pce].Secondary(); v != 0 {
			i.pce++
			return v
		}
	}
	return 0
}

func (i *iter) prevSecondary() int {
	for ; i.pce < len(i.Elems); i.pce++ {
		if v := i.Elems[len(i.Elems)-i.pce-1].Secondary(); v != 0 {
			i.pce++
			return v
		}
	}
	return 0
}

func (i *iter) nextTertiary() int {
	for ; i.pce < len(i.Elems); i.pce++ {
		if v := i.Elems[i.pce].Tertiary(); v != 0 {
			i.pce++
			return int(v)
		}
	}
	return 0
}

func compareLevel(f func(i *iter) int, a, b *iter) int {
	a.pce, b.pce = 0, 0
	for {
		va, vb := f(a), f(b)
		if va != vb {
			if va < vb {
				return -1
			}
			return 1
		} else if va == 0 {
			return 0
		}
	}
}

func (c *Collator) compare() int {
	ia, ib := &c._iter[0], &c._iter[1]
	if res := compareLevel((*iter).nextPrimary, ia, ib); res != 0 {
		return res
	}
	if !c.ignore[Secondary] {
		f := (*iter).nextSecondary
		if c.backwards {
			f = (*iter).prevSecondary
		}
		if res := compareLevel(f, ia, ib); res != 0 {
			return res
		}
	}
	if !c.ignore[Tertiary] || c.caseLevel {
		return compareLevel((*iter).nextTertiary, ia, ib)
	}
	return 0
}
