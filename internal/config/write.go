package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

// deviceBlock is the subset of Device a frontend writes back. Empty fields are
// left out so the loader's defaults apply, exactly as if the user had typed the
// block by hand without them.
type deviceBlock struct {
	Nickname  string    `toml:"nickname"`
	Host      string    `toml:"host,omitempty"`
	Root      string    `toml:"root,omitempty"`
	Transport Transport `toml:"transport,omitempty"`
	Mount     string    `toml:"mount,omitempty"`
}

// AppendDevice adds a [[device]] block to the end of a config file and returns
// the configuration as it loads afterwards.
//
// The file is appended to, never re-encoded: config.toml is hand-written, and
// marshalling the parsed struct back out would discard every comment and the
// user's ordering. A new array-of-tables entry at the end of a TOML document is
// always valid wherever the previous table left off.
//
// The result is written beside the original and loaded through LoadFile before
// it replaces anything, so a block that fails validation (a duplicate
// nickname, say) leaves the existing file untouched and returns the same error
// a hand edit would have produced.
func AppendDevice(file string, paths Paths, d Device) (Config, error) {
	return rewrite(file, paths, func(existing []byte) ([]byte, error) {
		var buf bytes.Buffer
		buf.Write(existing)
		startBlock(&buf)
		enc := toml.NewEncoder(&buf)
		enc.Indent = ""
		block := struct {
			Device []deviceBlock `toml:"device"`
		}{[]deviceBlock{{
			Nickname:  d.Nickname,
			Host:      d.Host,
			Root:      d.Root,
			Transport: d.Transport,
			Mount:     d.Mount,
		}}}
		if err := enc.Encode(block); err != nil {
			return nil, fmt.Errorf("encode device: %w", err)
		}
		return buf.Bytes(), nil
	}, nil)
}

// startBlock separates a table shelf adds from whatever the file ended with.
func startBlock(buf *bytes.Buffer) {
	if buf.Len() > 0 {
		if !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
			buf.WriteByte('\n')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("# Added by shelf.\n")
}

var (
	briefHeader = regexp.MustCompile(`^\s*\[\s*brief\s*\]\s*(#.*)?$`)
	anyHeader   = regexp.MustCompile(`^\s*\[`)
	// A key's value when it is a one-line string, with whatever follows it,
	// so a comment after the value survives the edit.
	stringValue = regexp.MustCompile(`^("(?:[^"\\]|\\.)*"|'[^']*')(.*)$`)
)

// SetBrief changes the [brief] table of a config file to want and returns the
// configuration as it loads afterwards.
//
// Only the lines of keys that changed are edited, for the reason AppendDevice
// appends: the file is hand-written. The edit is by line, which TOML's other
// spellings (dotted keys, inline tables, multi-line strings) would defeat, so
// the result is loaded and compared before it replaces anything: unless it
// says exactly what was asked and nothing else moved, the file is left alone.
func SetBrief(file string, paths Paths, want Brief) (Config, error) {
	return rewrite(file, paths, func(existing []byte) ([]byte, error) {
		have := Default()
		if err := toml.Unmarshal(existing, &have); err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		return editBrief(existing, have.Brief, want), nil
	}, func(before, after Config) error {
		if after.Brief == want {
			before.Brief, before.File = after.Brief, after.File
			if reflect.DeepEqual(before, after) {
				return nil
			}
		}
		return fmt.Errorf("the [brief] settings in %s are written in a way shelf can't edit safely; change them there by hand", file)
	})
}

func editBrief(existing []byte, have, want Brief) []byte {
	type setting struct{ key, have, want string }
	var changed []setting
	for _, s := range []setting{
		{"time", have.Time, want.Time},
		{"timezone", have.Timezone, want.Timezone},
		{"account", have.Account, want.Account},
		{"title", have.Title, want.Title},
		{"lookback", have.Lookback.Short(), want.Lookback.Short()},
	} {
		if s.have != s.want {
			changed = append(changed, s)
		}
	}
	if len(changed) == 0 {
		return existing
	}

	lines := strings.Split(string(existing), "\n")
	header := slices.IndexFunc(lines, briefHeader.MatchString)
	if header < 0 {
		buf := bytes.NewBuffer(bytes.Clone(existing))
		startBlock(buf)
		buf.WriteString("[brief]\n")
		for _, s := range changed {
			fmt.Fprintf(buf, "%s = %s\n", s.key, strconv.Quote(s.want))
		}
		return buf.Bytes()
	}

	end := len(lines)
	if i := slices.IndexFunc(lines[header+1:], anyHeader.MatchString); i >= 0 {
		end = header + 1 + i
	}
	last := header // the table's last key, after which new ones go
	for _, s := range changed {
		key := regexp.MustCompile(`^(\s*` + s.key + `\s*=\s*)(.*)$`)
		found := false
		for i := header + 1; i < end; i++ {
			m := key.FindStringSubmatch(lines[i])
			if m == nil {
				continue
			}
			rest := ""
			if v := stringValue.FindStringSubmatch(m[2]); v != nil {
				rest = v[2]
			}
			lines[i] = m[1] + strconv.Quote(s.want) + rest
			found = true
			break
		}
		if found {
			continue
		}
		for i := last + 1; i < end; i++ {
			if t := strings.TrimSpace(lines[i]); t != "" && !strings.HasPrefix(t, "#") {
				last = i
			}
		}
		lines = slices.Insert(lines, last+1, s.key+" = "+strconv.Quote(s.want))
		last++
		end++
	}
	return []byte(strings.Join(lines, "\n"))
}

// writeMu makes each edit of a config file whole within this process: the
// web UI can add a device and change the brief at the same moment, and the
// later rename would otherwise drop the earlier edit.
var writeMu sync.Mutex

// rewrite replaces a config file with edit's version of it.
//
// The result is written beside the original and loaded through LoadFile before
// it replaces anything. check, when set, sees the configuration before and
// after, and can still refuse.
func rewrite(file string, paths Paths, edit func([]byte) ([]byte, error), check func(before, after Config) error) (Config, error) {
	writeMu.Lock()
	defer writeMu.Unlock()

	// Write through a symlink rather than over it: a config.toml managed by a
	// dotfiles repo is commonly a link, and renaming onto the link would
	// replace it with a regular file.
	target := file
	if resolved, err := filepath.EvalSymlinks(file); err == nil {
		target = resolved
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("resolve %s: %w", file, err)
	}

	existing, err := os.ReadFile(target)
	mode := fs.FileMode(0o600) // may hold sync credentials; private by default
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return Config{}, fmt.Errorf("create config directory: %w", err)
		}
	case err != nil:
		return Config{}, fmt.Errorf("read %s: %w", target, err)
	default:
		if info, err := os.Stat(target); err == nil {
			mode = info.Mode().Perm()
		}
	}

	edited, err := edit(existing)
	if err != nil {
		return Config{}, err
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".config-*.toml")
	if err != nil {
		return Config{}, fmt.Errorf("stage config: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return Config{}, fmt.Errorf("stage config: %w", err)
	}
	if _, err := tmp.Write(edited); err != nil {
		tmp.Close()
		return Config{}, fmt.Errorf("stage config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return Config{}, fmt.Errorf("stage config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Config{}, fmt.Errorf("stage config: %w", err)
	}

	cfg, err := LoadFile(tmpName, paths)
	if err != nil {
		return Config{}, err
	}
	if check != nil {
		before, err := LoadFile(target, paths)
		if err != nil {
			return Config{}, err
		}
		if err := check(before, cfg); err != nil {
			return Config{}, err
		}
	}
	if err := os.Rename(tmpName, target); err != nil {
		return Config{}, fmt.Errorf("save %s: %w", target, err)
	}
	committed = true

	cfg.File = file
	return cfg, nil
}
