package vm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Static files (stage 36): the natives behind serveStatic in
// stdlib/modules/http.tsv. Go does what must not be wrong, mapping a URL path
// to a file under a root without ever leaving it, and opening the file through
// the permission gate. The headers, conditionals and ranges are TSX-VM code.

// staticSegments splits a URL path into safe segments, or reports that the
// path must not be served: a ".." (even if it came percent-encoded), a NUL, a
// backslash, a drive or stream colon, or (unless dotfiles) a name starting
// with a dot.
func staticSegments(urlPath string, dotfiles bool) ([]string, bool) {
	dec, err := url.PathUnescape(urlPath)
	if err != nil || strings.ContainsAny(dec, "\x00\\") {
		return nil, false
	}
	var out []string
	for _, seg := range strings.Split(dec, "/") {
		switch {
		case seg == "" || seg == ".":
			continue
		case seg == ".." || strings.Contains(seg, ":"):
			return nil, false
		case !dotfiles && strings.HasPrefix(seg, "."):
			return nil, false
		}
		out = append(out, seg)
	}
	return out, true
}

// staticRootDir resolves root to a real directory.
func (h *Host) staticRootDir(root string) (string, error) {
	abs, err := filepath.Abs(h.resolvePath(root))
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", errors.New("not a directory")
	}
	return real, nil
}

// openUnder opens the regular file or directory at rel under rootReal, only
// if its real path stays inside rootReal (symlinks included) and the gate
// allows reading it. A missing file is (nil, nil).
func (h *Host) openUnder(rootReal string, rel []string) (*os.File, os.FileInfo, error) {
	real, err := filepath.EvalSymlinks(filepath.Join(append([]string{rootReal}, rel...)...))
	if err != nil || !within(real, rootReal) {
		return nil, nil, nil
	}
	if err := h.CheckPath(false, real); err != nil {
		return nil, nil, err
	}
	// A FIFO or device would block os.Open (and the VM thread with it): look
	// before opening, and open O_NONBLOCK|O_NOFOLLOW so a swap after the look
	// cannot block either (security P3).
	if pre, err := os.Lstat(real); err != nil || !(pre.Mode().IsRegular() || pre.IsDir()) {
		return nil, nil, nil
	}
	f, err := os.OpenFile(real, staticOpenFlags, 0)
	if err != nil {
		return nil, nil, nil
	}
	st, err := f.Stat()
	if err != nil || !(st.Mode().IsRegular() || st.IsDir()) {
		f.Close()
		return nil, nil, nil
	}
	return f, st, nil
}

// rangeBody reads at most n bytes of f and closes f.
type rangeBody struct {
	io.Reader
	f *os.File
}

func (r rangeBody) Close() error { return r.f.Close() }

func init() {
	register(map[string]NativeFunc{
		// staticOpen(root, urlPath, index, dotfiles) is [] when nothing matches,
		// ["redirect"] for a directory asked without a trailing slash, or
		// ["file", streamId, size, mtimeMs, extension, lastModified].
		"Http.staticOpen": func(m *Machine, a []Value) (Value, error) {
			root, urlPath, index, dotfiles := asStr(a[0]), asStr(a[1]), asBool(a[2]), asBool(a[3])
			none := m.strsValue([]string{})
			segs, ok := staticSegments(urlPath, dotfiles)
			if !ok {
				return none, nil
			}
			rootReal, err := m.host.staticRootDir(root)
			if err != nil {
				return none, nil
			}
			f, st, err := m.host.openUnder(rootReal, segs)
			if err != nil {
				return Null, err
			}
			if f == nil {
				return none, nil
			}
			if st.IsDir() {
				f.Close()
				if !index {
					return none, nil
				}
				if !strings.HasSuffix(urlPath, "/") {
					if f, _, err = m.host.openUnder(rootReal, append(segs, "index.html")); err != nil || f == nil {
						return none, err
					}
					f.Close()
					return m.strsValue([]string{"redirect"}), nil
				}
				if f, st, err = m.host.openUnder(rootReal, append(segs, "index.html")); err != nil || f == nil {
					return none, err
				}
				if st.IsDir() {
					f.Close()
					return none, nil
				}
			}
			id := m.net.id()
			m.net.streams[id] = f
			ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(f.Name()), "."))
			return m.strsValue([]string{"file", strconv.Itoa(id), strconv.FormatInt(st.Size(), 10),
				strconv.FormatInt(st.ModTime().UnixMilli(), 10), ext, st.ModTime().UTC().Format(http.TimeFormat), staticETag(st.Size(), st.ModTime().UnixMilli())}), nil
		},
		// httpDate(text) is the time in milliseconds of an HTTP date, NaN if invalid.
		"Http.httpDate": func(_ *Machine, a []Value) (Value, error) {
			t, err := http.ParseTime(asStr(a[0]))
			if err != nil {
				return Num(math.NaN()), nil
			}
			return Num(float64(t.UnixMilli())), nil
		},
	}, true)
	register(map[string]NativeFunc{
		// staticRoot(root) fails now if root cannot be served: denied, missing
		// or not a directory.
		"Http.staticRoot": func(m *Machine, a []Value) (Value, error) {
			root := asStr(a[0])
			if err := m.host.CheckPath(false, root); err != nil {
				return Null, err
			}
			if _, err := m.host.staticRootDir(root); err != nil {
				return Null, plainError(KindError, "serveStatic: root %q cannot be served: %s", root, errText(err))
			}
			return Null, nil
		},
		// staticRange(id, start, length) narrows an open file to that window.
		"Http.staticRange": func(m *Machine, a []Value) (Value, error) {
			id, start, n := int(asNum(a[0])), int64(asNum(a[1])), int64(asNum(a[2]))
			f, ok := m.net.streams[id].(*os.File)
			if !ok {
				return Null, nil
			}
			if _, err := f.Seek(start, io.SeekStart); err != nil {
				return Null, plainError(KindError, "serveStatic: %s", errText(err))
			}
			m.net.streams[id] = rangeBody{Reader: io.LimitReader(f, n), f: f}
			return Null, nil
		},
	}, false)
}

func errText(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return fmt.Sprint(err)
}

// staticETag is a weak validator that does not reveal the file's size and
// modification time: a short hash of both.
func staticETag(size, mtimeMs int64) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(size, 10) + "-" + strconv.FormatInt(mtimeMs, 10)))
	return `W/"` + hex.EncodeToString(sum[:8]) + `"`
}
