package dict

import (
	"bytes"
	"errors"
	"io"
	"os"
)

// sortedFile is a WNDB file whose lines are sorted bytewise by their first
// space-separated field: an index.<pos> or a <pos>.exc.
//
// It is searched where it lies rather than loaded. index.noun alone is ~4 MB,
// and shelf runs on hosts where holding four of them in memory for an
// occasional lookup is not a fair trade. ReadAt does not move a shared file
// offset, so a sortedFile is safe for concurrent use without a lock.
type sortedFile struct {
	f    *os.File
	size int64
}

func openSorted(path string) (*sortedFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &sortedFile{f: f, size: st.Size()}, nil
}

func (s *sortedFile) Close() error { return s.f.Close() }

// maxLine bounds a single line. The longest line in the 2025 index files is
// under 600 bytes and the longest data line a few KB; a file without a newline
// in this span is not a WNDB file, and reading on would mean reading all of it.
const maxLine = 64 << 10

var errLineTooLong = errors.New("dict: line too long")

// readLineAt returns the bytes from off up to, not including, the next '\n'
// or end of file.
func readLineAt(r io.ReaderAt, off int64) ([]byte, error) {
	var (
		line []byte
		buf  [512]byte
	)
	for {
		n, err := r.ReadAt(buf[:], off)
		if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
			return append(line, buf[:i]...), nil
		}
		line = append(line, buf[:n]...)
		off += int64(n)
		if err == io.EOF {
			return line, nil
		}
		if err != nil {
			return nil, err
		}
		if len(line) > maxLine {
			return nil, errLineTooLong
		}
	}
}

// lineFrom returns the first line starting at or after off, and where it
// starts. A start at or past the end of the file means there is none.
func (s *sortedFile) lineFrom(off int64) (int64, []byte, error) {
	if off > 0 {
		// Reading from off-1 lands on the '\n' itself when off is already a
		// line start, and otherwise consumes the rest of the line off is in.
		rest, err := readLineAt(s.f, off-1)
		if err != nil {
			return 0, nil, err
		}
		off = off - 1 + int64(len(rest)) + 1
	}
	if off >= s.size {
		return s.size, nil, nil
	}
	line, err := readLineAt(s.f, off)
	return off, line, err
}

// key is a line's first field. The licence header lines that open every WNDB
// file start with two spaces, so their key is empty and sorts before every
// lemma, which keeps the header consistent with the file's order.
func key(line []byte) []byte {
	if i := bytes.IndexByte(line, ' '); i >= 0 {
		return line[:i]
	}
	return line
}

// lookup returns every line whose key is exactly target, in file order.
// Exception files repeat a key once per base form ("axes ax", "axes axis"),
// so this finds the first such line and reads forward rather than stopping at
// whichever match a plain binary search happens to hit.
func (s *sortedFile) lookup(target string) ([][]byte, error) {
	t := []byte(target)

	// Invariant: every line starting before lo has a key < target, and every
	// line starting at or after hi has a key >= target. lo is always 0 or a
	// line start; hi is any byte offset.
	lo, hi := int64(0), s.size
	for lo < hi {
		mid := lo + (hi-lo)/2
		start, line, err := s.lineFrom(mid)
		if err != nil {
			return nil, err
		}
		if start >= hi {
			// No line starts in [mid, hi), so the boundary is below mid.
			hi = mid
			continue
		}
		if bytes.Compare(key(line), t) < 0 {
			lo = start + int64(len(line)) + 1
		} else {
			hi = mid
		}
	}

	var out [][]byte
	for off := lo; off < s.size; {
		line, err := readLineAt(s.f, off)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(key(line), t) {
			break
		}
		out = append(out, line)
		off += int64(len(line)) + 1
	}
	return out, nil
}
