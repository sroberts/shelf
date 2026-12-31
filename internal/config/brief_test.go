package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setBrief(t *testing.T, original string, change func(*Brief)) (string, Config, error) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "config.toml")
	if original != "" {
		if err := os.WriteFile(file, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := LoadFile(file, testPaths(dir))
	if err != nil {
		t.Fatal(err)
	}
	want := cfg.Brief
	change(&want)
	cfg, err = SetBrief(file, testPaths(dir), want)
	if err == nil && cfg.Brief != want {
		t.Errorf("brief = %+v, want %+v", cfg.Brief, want)
	}
	data, _ := os.ReadFile(file)
	return string(data), cfg, err
}

func TestSetBriefEditsOnlyWhatChanged(t *testing.T) {
	for name, tc := range map[string]struct {
		original, want string
		change         func(*Brief)
	}{
		"no file": {
			"", "# Added by shelf.\n[brief]\ntime = \"05:30\"\n",
			func(b *Brief) { b.Time = "05:30" },
		},
		"no table": {
			"[kosync]\nuser = \"x4\"", "[kosync]\nuser = \"x4\"\n\n# Added by shelf.\n[brief]\naccount = \"x4\"\n",
			func(b *Brief) { b.Account = "x4" },
		},
		"values keep their comments and neighbours": {
			"# mine\n[ brief ] # daily\ntime = '05:30' # early\n  title = \"A \\\"b\\\"\"  # t\n\n# readers\n[[device]]\nnickname = \"r\"\n",
			"# mine\n[ brief ] # daily\ntime = \"06:00\" # early\n  title = \"C # d\"  # t\nlookback = \"48h\"\n\n# readers\n[[device]]\nnickname = \"r\"\n",
			func(b *Brief) {
				b.Time, b.Title, b.Lookback = "06:00", "C # d", Duration{48 * time.Hour}
			},
		},
		"off": {
			"[brief]\ntime = \"05:30\"\n[ui]\ntheme = \"dark\"\n", "[brief]\ntime = \"\"\n[ui]\ntheme = \"dark\"\n",
			func(b *Brief) { b.Time = "" },
		},
		"a key of the same name in another table": {
			"[opds]\ntitle = \"Books\"\n[brief]\n", "[opds]\ntitle = \"Books\"\n[brief]\ntitle = \"News\"\n",
			func(b *Brief) { b.Title = "News" },
		},
		"nothing": {"[brief]\ntime = \"05:30\"", "[brief]\ntime = \"05:30\"", func(*Brief) {}},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := setBrief(t, tc.original, tc.change)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("file:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// TOML has spellings a line edit can't follow. The file must then be left as
// it was, not half changed.
func TestSetBriefLeavesWhatItCannotEdit(t *testing.T) {
	for name, original := range map[string]string{
		"dotted":     "brief.time = \"05:30\"\n",
		"inline":     "brief = { time = \"05:30\" }\n",
		"multi-line": "[brief]\ntitle = \"\"\"\nOld\"\"\"\ntime = \"05:30\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := setBrief(t, original, func(b *Brief) { b.Time, b.Title = "06:00", "New" })
			if err == nil {
				t.Fatalf("no error; file:\n%s", got)
			}
			if got != original {
				t.Errorf("file changed:\n%s", got)
			}
		})
	}
	_, _, err := setBrief(t, "[brief]\n", func(b *Brief) { b.Time = "25:00" })
	if err == nil || !strings.Contains(err.Error(), "HH:MM") {
		t.Errorf("a bad time: %v", err)
	}
}

func TestDurationShort(t *testing.T) {
	for d, want := range map[time.Duration]string{
		24 * time.Hour: "24h", 90 * time.Minute: "1h30m", 10 * time.Minute: "10m", 10 * time.Second: "10s", time.Hour + 10*time.Second: "1h0m10s", 0: "0s",
	} {
		if got := (Duration{d}).Short(); got != want {
			t.Errorf("%v = %q, want %q", d, got, want)
		}
	}
}
