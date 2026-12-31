// Package config loads shelf's TOML configuration and resolves the XDG
// directories shelf reads and writes.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"
)

// Transport selects how shelf moves bytes to a device.
type Transport string

const (
	TransportWS     Transport = "ws"     // WebSocket on :81, the primary path
	TransportHTTP   Transport = "http"   // POST /upload multipart
	TransportWebDAV Transport = "webdav" // PUT; designed in spec.md, not implemented
	TransportSD     Transport = "sd"     // direct SD-card mount
)

// Chunk size bounds. The device runs on an ESP32-C3 with roughly 380 KB of
// usable RAM and a 4 KB write buffer, so oversized chunks are a real failure
// mode rather than a tuning inefficiency.
//
// These mirror internal/device: the device refuses frames above ~15 KB, so a
// config that validated a larger value would pass here and fail at upload.
const (
	MinChunkSize     = 4 * 1024
	MaxChunkSize     = 15 * 1024
	DefaultChunkSize = 8 * 1024
)

// Config is the parsed contents of config.toml.
type Config struct {
	LibraryRoot    string `toml:"library_root"`
	Inbox          string `toml:"inbox"`
	NamingTemplate string `toml:"naming_template"`

	UI      UI       `toml:"ui"`
	Kosync  Kosync   `toml:"kosync"`
	OPDS    OPDS     `toml:"opds"`
	Devices []Device `toml:"device"`
	Convert Convert  `toml:"convert"`
	Sync    Sync     `toml:"sync"`
	Brief   Brief    `toml:"brief"`

	// Paths is resolved at load time, not read from the file.
	Paths Paths `toml:"-"`

	// File is the config file this was loaded from, whether or not it exists.
	// Recorded so a frontend that adds a device writes back to the file the
	// user pointed --config at, not to the default location.
	File string `toml:"-"`
}

// UI holds presentation preferences. Unused until the TUI lands in M3, but
// parsed now so an existing config file does not start erroring later.
type UI struct {
	Theme    string `toml:"theme"`    // auto | light | dark
	Graphics string `toml:"graphics"` // auto | kitty | sixel | ascii | none
}

// Device describes one configured e-reader.
type Device struct {
	Nickname  string    `toml:"nickname"`
	Host      string    `toml:"host"` // empty triggers discovery
	Root      string    `toml:"root"` // device-side path, always forward-slash
	Transport Transport `toml:"transport"`
	ChunkSize int       `toml:"chunk_size"`
	Optimize  bool      `toml:"optimize"`
	Profile   string    `toml:"profile"`
	Mount     string    `toml:"mount"` // SD transport only
	// ReaderAccount is the account this reader signs in to shelf's catalog
	// with. It links the deliveries the reader fetched for itself, which it
	// saves under /Shelf, to this device, so sync neither uploads a second
	// copy of them nor reports them as files it does not know.
	ReaderAccount string `toml:"reader_account"`
}

// Kosync configures reading-progress sync.
//
// The device pushes progress to a kosync server; shelf runs one with
// `shelf serve` and reads from the same store to show percentages.
type Kosync struct {
	// User is whose progress the library table shows. Empty disables the
	// percentage column rather than guessing between accounts.
	User string `toml:"user"`
	// Listen is the default address for `shelf serve`.
	Listen string `toml:"listen"`
}

// OPDS configures the catalog served by `shelf serve`.
type OPDS struct {
	// Title names the catalog in the reader's server list and in every feed.
	Title string `toml:"title"`
	// PageSize is how many entries a feed carries. Clamped to what the
	// firmware's parser will actually read; see internal/opds/compat.go.
	PageSize int `toml:"page_size"`
	// Anonymous serves the catalog without a password. Off by default: the
	// listener binds to every interface, and the accounts already exist.
	Anonymous bool `toml:"anonymous"`
	// Disabled turns the catalog off, leaving progress sync running.
	Disabled bool `toml:"disabled"`
}

// Convert configures the conversion pipeline.
type Convert struct {
	PDF     string   `toml:"pdf"`
	Timeout Duration `toml:"timeout"`
}

// Sync tunes the transfer executor.
type Sync struct {
	InterOpDelay Duration `toml:"inter_op_delay"`
	MaxRetries   int      `toml:"max_retries"`
	Prune        bool     `toml:"prune"`
}

// Brief configures the morning brief `shelf serve` builds each day from the
// mail it imported, and queues for a reader account.
type Brief struct {
	// Time is the local time of day to build it, as "HH:MM". Empty turns
	// the brief off.
	Time string `toml:"time"`
	// Timezone is an IANA name such as "America/New_York". Empty means the
	// server's local time zone.
	Timezone string `toml:"timezone"`
	// Account is the reader account it is delivered to. Empty means
	// [kosync] user, or the only account there is.
	Account string `toml:"account"`
	// Title names each brief; the date is appended. Default "Morning Brief".
	Title string `toml:"title"`
	// Lookback is how far back the brief reaches for mail. Default 24h.
	Lookback Duration `toml:"lookback"`
}

// BriefClock parses Time into hour and minute, and Timezone into a
// location. ok is false when the brief is off.
func (b Brief) BriefClock() (hour, minute int, loc *time.Location, ok bool, err error) {
	if strings.TrimSpace(b.Time) == "" {
		return 0, 0, nil, false, nil
	}
	t, err := time.Parse("15:04", strings.TrimSpace(b.Time))
	if err != nil {
		return 0, 0, nil, false, fmt.Errorf("brief time %q is not HH:MM", b.Time)
	}
	loc = time.Local
	if tz := strings.TrimSpace(b.Timezone); tz != "" {
		if loc, err = time.LoadLocation(tz); err != nil {
			return 0, 0, nil, false, fmt.Errorf("brief timezone %q: %w", tz, err)
		}
	}
	return t.Hour(), t.Minute(), loc, true, nil
}

// Duration wraps time.Duration so TOML can carry human strings like "150ms".
type Duration struct{ time.Duration }

// Short is the duration as a person writes it: 24h, not 24h0m0s.
func (d Duration) Short() string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// UnmarshalText implements encoding.TextUnmarshaler for TOML decoding.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", text, err)
	}
	d.Duration = v
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// Default returns the configuration shelf uses when no file exists.
func Default() Config {
	return Config{
		LibraryRoot: "~/Books",
		// Inbox is deliberately left empty so it is derived from library_root.
		// Defaulting it to a literal ~/Books/_inbox would leave the inbox
		// pointing at the wrong place for anyone who sets library_root and
		// nothing else, which is the common case.
		Inbox:          "",
		NamingTemplate: "{author}/{series} {series_index:02d} - {title}",
		UI:             UI{Theme: "auto", Graphics: "auto"},
		Kosync:         Kosync{Listen: ":8080"},
		Convert:        Convert{PDF: "decant", Timeout: Duration{10 * time.Minute}},
		Sync: Sync{
			InterOpDelay: Duration{150 * time.Millisecond},
			MaxRetries:   3,
			Prune:        false,
		},
		Brief: Brief{Title: "Morning Brief", Lookback: Duration{24 * time.Hour}},
	}
}

// Load reads config.toml from the standard location. A missing file is not an
// error: shelf works out of the box against ~/Books.
func Load() (Config, error) {
	paths, err := DefaultPaths()
	if err != nil {
		return Config{}, err
	}
	return LoadFile(paths.ConfigFile(), paths)
}

// LoadFile reads a specific config file. Exported so tests and --config can
// point at an arbitrary path.
func LoadFile(file string, paths Paths) (Config, error) {
	cfg := Default()
	cfg.Paths = paths
	cfg.File = file
	// Under Outpost the books default to living inside storage too, so the
	// library is in the backup alongside the index and shelves that describe
	// it. A library_root in the file, or --library, still wins.
	if dir := paths.LibraryDir(); dir != "" {
		cfg.LibraryRoot = dir
	}

	data, err := os.ReadFile(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// No file is a supported state; fall through with defaults.
	case err != nil:
		return Config{}, fmt.Errorf("read %s: %w", file, err)
	default:
		if err := toml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", file, err)
		}
	}

	if err := cfg.normalize(); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// normalize expands ~ and fills in per-device defaults.
func (c *Config) normalize() error {
	var err error
	if c.LibraryRoot, err = expandHome(c.LibraryRoot); err != nil {
		return err
	}
	if c.LibraryRoot, err = filepath.Abs(c.LibraryRoot); err != nil {
		return fmt.Errorf("resolve library_root: %w", err)
	}

	if c.Inbox == "" {
		c.Inbox = filepath.Join(c.LibraryRoot, "_inbox")
	} else {
		if c.Inbox, err = expandHome(c.Inbox); err != nil {
			return err
		}
		if c.Inbox, err = filepath.Abs(c.Inbox); err != nil {
			return fmt.Errorf("resolve inbox: %w", err)
		}
	}

	for i := range c.Devices {
		d := &c.Devices[i]
		if d.Transport == "" {
			d.Transport = TransportWS
		}
		if d.Root == "" {
			d.Root = "/Books"
		}
		// Device paths are always forward-slash, never filepath-joined.
		d.Root = "/" + strings.Trim(strings.ReplaceAll(d.Root, "\\", "/"), "/")
		if d.ChunkSize == 0 {
			d.ChunkSize = DefaultChunkSize
		}
		// As kosync.NormalizeUsername does to the names it stores.
		d.ReaderAccount = strings.TrimSpace(d.ReaderAccount)
		if d.Mount != "" {
			if d.Mount, err = expandHome(d.Mount); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate rejects configurations that would fail confusingly later.
func (c *Config) Validate() error {
	if c.NamingTemplate == "" {
		return errors.New("naming_template must not be empty")
	}
	if _, _, _, _, err := c.Brief.BriefClock(); err != nil {
		return err
	}
	if c.Brief.Lookback.Duration < 0 {
		return errors.New("brief lookback must not be negative")
	}

	seen := make(map[string]bool, len(c.Devices))
	for i, d := range c.Devices {
		where := fmt.Sprintf("device %d", i)
		if d.Nickname != "" {
			where = fmt.Sprintf("device %q", d.Nickname)
		}

		if d.Nickname == "" {
			return fmt.Errorf("%s: nickname is required", where)
		}
		// The nickname names the device's manifest file on disk
		// (Paths.DeviceStateFile), and the API takes it from a request
		// body, so a separator would put that file anywhere.
		if strings.ContainsAny(d.Nickname, `/\`) || strings.ContainsFunc(d.Nickname, unicode.IsControl) {
			return fmt.Errorf("%s: nickname must not contain a slash, a backslash or a control character", where)
		}
		if seen[d.Nickname] {
			return fmt.Errorf("duplicate device nickname %q", d.Nickname)
		}
		seen[d.Nickname] = true

		switch d.Transport {
		case TransportWS, TransportHTTP:
			// Network transports discover the host when it is not set.
		case TransportSD:
			if d.Mount == "" {
				return fmt.Errorf("%s: transport \"sd\" requires mount", where)
			}
		case TransportWebDAV:
			// Rejected here rather than at the call sites, because every path
			// that reaches a device builds its own client -- the CLI through
			// deviceClient, the TUI directly in syncview and devices. A guard
			// in one of them is a guard the others route around.
			//
			// Silently falling back to the WebSocket path would be worse than
			// refusing: the sync would appear to work while ignoring what the
			// config asked for.
			return fmt.Errorf(
				"%s: the WebDAV transport is not implemented yet; use \"ws\" or \"http\"", where)
		default:
			return fmt.Errorf("%s: unknown transport %q", where, d.Transport)
		}

		if d.ChunkSize < MinChunkSize || d.ChunkSize > MaxChunkSize {
			return fmt.Errorf("%s: chunk_size %d out of range [%d, %d]",
				where, d.ChunkSize, MinChunkSize, MaxChunkSize)
		}
	}

	if c.Sync.MaxRetries < 1 {
		return fmt.Errorf("sync.max_retries must be at least 1, got %d", c.Sync.MaxRetries)
	}
	if c.Sync.InterOpDelay.Duration < 0 {
		return errors.New("sync.inter_op_delay must not be negative")
	}
	return nil
}

// DeviceByName returns the named device, or the only configured device when
// name is empty. Ambiguity is an error rather than a silent guess: picking the
// wrong device means writing books to hardware the user did not mean.
func (c *Config) DeviceByName(name string) (Device, error) {
	if len(c.Devices) == 0 {
		return Device{}, errors.New("no devices configured; add a [[device]] block to config.toml")
	}
	if name == "" {
		if len(c.Devices) == 1 {
			return c.Devices[0], nil
		}
		return Device{}, fmt.Errorf("multiple devices configured; pass --device with one of: %s",
			strings.Join(c.DeviceNames(), ", "))
	}
	for _, d := range c.Devices {
		if d.Nickname == name {
			return d, nil
		}
	}
	return Device{}, fmt.Errorf("no device named %q; configured: %s",
		name, strings.Join(c.DeviceNames(), ", "))
}

// DeviceNames lists configured device nicknames in file order.
func (c *Config) DeviceNames() []string {
	names := make([]string, len(c.Devices))
	for i, d := range c.Devices {
		names[i] = d.Nickname
	}
	return names
}
