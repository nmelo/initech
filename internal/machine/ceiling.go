// Package machine reads the machine ceiling and the per-agent watch limit
// from machine.yaml in the user's initech config folder. The ceiling covers
// awake Claude sessions, free memory and CPU use across all rigs on the Mac.
// The five-minute load applies when CPU use is unavailable. Each rig's
// window 1 writes its awake count to the fleet folder once a minute.
// A Gate combines the sum with the system readings to decide whether
// one more agent may start or wake.
//
// The package holds no rig state and imports nothing from the TUI: the
// numbers come in as a Reading, the decision goes out as a bool and words.
package machine

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Ceiling holds the configurable limits. Sessions and FreeMemoryGB always
// apply. Load replaces the fixed CPU limit only when CPU use is unavailable.
type Ceiling struct {
	Sessions     int     `yaml:"sessions"`
	FreeMemoryGB float64 `yaml:"free_memory_gb"`
	Load         float64 `yaml:"load"`
	// FreeSource names where FreeMemoryGB came from, for the fleet line:
	// SourceDefault, "20% of <n> GB", or SourceFile.
	FreeSource string `yaml:"-"`
}

const (
	// DefaultFreeCapGB is the most the free memory default can be.
	DefaultFreeCapGB = 8.0
	// DefaultFreePercent is the share of total memory the free memory
	// default is, on a machine where that is less than the cap.
	DefaultFreePercent = 20
	// SourceDefault says the free memory value is the default cap.
	SourceDefault = "default"
	// SourceFile says the free memory value was set in machine.yaml.
	SourceFile = FileName
)

// CeilingFor is the ceiling with no machine.yaml on a machine of totalGB:
// 40 sessions, load 30, and free memory the lower of DefaultFreeCapGB and
// DefaultFreePercent of total. An unknown total (0 or less) keeps the cap.
func CeilingFor(totalGB float64) Ceiling {
	c := DefaultCeiling
	if share := totalGB * DefaultFreePercent / 100; totalGB > 0 && share < DefaultFreeCapGB {
		c.FreeMemoryGB = math.Round(share*10) / 10
		c.FreeSource = fmt.Sprintf("%d%% of %s GB", DefaultFreePercent, num(math.Round(totalGB*10)/10))
	}
	return c
}

// DefaultCeiling is the ceiling when machine.yaml is absent or leaves a
// key out.
var DefaultCeiling = Ceiling{Sessions: 40, FreeMemoryGB: DefaultFreeCapGB, Load: 30, FreeSource: SourceDefault}

// FileName is the machine-level file's name inside Dir.
const FileName = "machine.yaml"

// DirEnv names the machine folder outright when set. A test rig sets it so
// its initech reads a scratch ceiling while the agents it starts keep the
// real HOME, and with it their own login and settings.
const DirEnv = "INITECH_MACHINE_DIR"

// Dir is the machine-level initech folder: DirEnv when set, otherwise the
// user's config folder plus "initech" (~/Library/Application Support/initech
// on macOS).
func Dir() (string, error) {
	if d := os.Getenv(DirEnv); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("machine folder: %w", err)
	}
	return filepath.Join(base, "initech"), nil
}

// LoadCeiling reads the same file as LoadSettings for a caller that needs
// only the ceiling. Either document can fail the load.
func LoadCeiling(dir string, totalGB float64) (Ceiling, error) {
	s, err := LoadSettings(dir, totalGB)
	return s.Ceiling, err
}

// Settings holds one complete machine.yaml reading. A zero watch limit
// leaves the store's default in effect.
type Settings struct {
	Ceiling            Ceiling
	MaxWaitingPerOwner int
}

// LoadSettings reads both documents together. Older readers unmarshal only
// the first document and reject unknown keys there, so watches go after ---.
// An absent file or omitted key keeps its default.
func LoadSettings(dir string, totalGB float64) (Settings, error) {
	defaults := Settings{Ceiling: CeilingFor(totalGB)}
	path := filepath.Join(dir, FileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	if err != nil {
		return defaults, fmt.Errorf("read %s: %w", path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err == io.EOF {
		return defaults, nil
	} else if err != nil {
		if watchDocumentStarted(data, err) {
			return defaults, watchLimitError(path, data, err)
		}
		return defaults, fmt.Errorf("%s: %w", path, err)
	}
	ceiling, err := parseCeiling(path, doc.Content[0], defaults.Ceiling)
	if err != nil {
		return defaults, err
	}
	limit, err := readWatchLimit(dec)
	if err != nil {
		return defaults, watchLimitError(path, data, err)
	}
	return Settings{Ceiling: ceiling, MaxWaitingPerOwner: limit}, nil
}

// yaml.v3 can scan into the second document before returning the first.
// On that error path, check how many documents started before the bad line.
func watchDocumentStarted(data []byte, err error) bool {
	var line int
	if _, scanErr := fmt.Sscanf(err.Error(), "yaml: line %d:", &line); scanErr != nil || line < 2 {
		return false
	}
	lines := bytes.SplitN(data, []byte("\n"), line)
	if len(lines) < line {
		return false
	}
	prefix := data[:len(data)-len(lines[line-1])]
	dec := yaml.NewDecoder(bytes.NewReader(prefix))
	var doc yaml.Node
	return dec.Decode(&doc) == nil && dec.Decode(&doc) == nil
}

func watchLimitError(path string, data []byte, err error) error {
	// yaml.v3 counts this parser error from zero. At EOF the mark is
	// already past the last line of content, so keep that last line.
	const missingNode = "yaml: line %d: did not find expected node content"
	var line int
	if _, scanErr := fmt.Sscanf(err.Error(), missingNode, &line); scanErr == nil &&
		line <= bytes.Count(bytes.TrimRight(data, " \r\n\t"), []byte("\n")) {
		err = fmt.Errorf(missingNode, line+1)
	}
	if !strings.Contains(err.Error(), "line ") {
		err = fmt.Errorf("line %d: %w", watchSettingLine(data), err)
	}
	return fmt.Errorf("%s: watches.max_waiting_per_owner: %w", path, err)
}

// yaml.v3 omits the line for some errors, such as an undefined alias.
// Point to the setting or, if absent, the last non-comment line.
func watchSettingLine(data []byte) int {
	line, last := 0, 1
	for raw := range bytes.Lines(data) {
		line++
		content, _, _ := bytes.Cut(raw, []byte("#"))
		if bytes.Contains(content, []byte("max_waiting_per_owner")) {
			return line
		}
		if len(bytes.TrimSpace(content)) > 0 {
			last = line
		}
	}
	return last
}

func parseCeiling(path string, top *yaml.Node, c Ceiling) (Ceiling, error) {
	if top.Kind != yaml.MappingNode {
		return c, fmt.Errorf("%s: must be a map with one key, ceiling:", path)
	}
	var ceiling *yaml.Node
	for i := 0; i+1 < len(top.Content); i += 2 {
		if k := top.Content[i].Value; k != "ceiling" {
			return c, fmt.Errorf("%s: %s: not a machine key (the file holds ceiling:)", path, k)
		}
		ceiling = top.Content[i+1]
	}
	if ceiling == nil {
		return c, nil
	}
	if ceiling.Kind != yaml.MappingNode {
		return c, fmt.Errorf("%s: ceiling: must be a map of sessions, free_memory_gb and load", path)
	}
	for i := 0; i+1 < len(ceiling.Content); i += 2 {
		key, val := ceiling.Content[i].Value, ceiling.Content[i+1]
		switch key {
		case "sessions":
			var n int
			if val.ShortTag() != "!!int" || val.Decode(&n) != nil || n <= 0 {
				return c, fmt.Errorf("%s: ceiling.sessions: %q is not a whole number above 0", path, val.Value)
			}
			c.Sessions = n
		case "free_memory_gb":
			var f float64
			if val.Decode(&f) != nil || f < 0 {
				return c, fmt.Errorf("%s: ceiling.free_memory_gb: %q is not a number of GB, 0 or more", path, val.Value)
			}
			c.FreeMemoryGB, c.FreeSource = f, SourceFile
		case "load":
			var f float64
			if val.Decode(&f) != nil || f <= 0 {
				return c, fmt.Errorf("%s: ceiling.load: %q is not a number above 0", path, val.Value)
			}
			c.Load = f
		default:
			return c, fmt.Errorf("%s: ceiling.%s: not a ceiling key (sessions, free_memory_gb, load)", path, key)
		}
	}
	return c, nil
}

func readWatchLimit(dec *yaml.Decoder) (int, error) {
	var limit int
	for number := 2; ; number++ {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if err == io.EOF {
			return limit, nil
		}
		if err != nil {
			return 0, err
		}
		node := doc.Content[0]
		// yaml.v3 represents a separator followed by only comments or
		// whitespace as an empty plain scalar. Keep checking for extra data.
		if node.Kind == yaml.ScalarNode && node.Value == "" && node.Style == 0 && node.Anchor == "" {
			continue
		}
		if number > 2 {
			return 0, fmt.Errorf("line %d: unexpected document %d", node.Line, number)
		}
		limit, err = parseWatchLimit(node)
		if err != nil {
			return 0, err
		}
	}
}

func parseWatchLimit(node *yaml.Node) (int, error) {
	for _, key := range []string{"watches", "max_waiting_per_owner"} {
		if node.Kind != yaml.MappingNode {
			return 0, fmt.Errorf("line %d: expected a map containing %s", node.Line, key)
		}
		if len(node.Content) == 0 {
			node = nil
			break
		}
		if k := node.Content[0]; k.Value != key {
			return 0, fmt.Errorf("line %d: unexpected key %q, want %s", k.Line, k.Value, key)
		}
		if len(node.Content) > 2 {
			k := node.Content[2]
			return 0, fmt.Errorf("line %d: unexpected additional key %q", k.Line, k.Value)
		}
		node = node.Content[1]
	}
	var n int
	if node != nil && (node.ShortTag() != "!!int" || node.Decode(&n) != nil || n <= 0) {
		return 0, fmt.Errorf("line %d: expected a whole number above 0", node.Line)
	}
	return n, nil
}
