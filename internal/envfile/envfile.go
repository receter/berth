// Package envfile reads and writes a project's .env file and masks its
// values in text that leaves the server.
//
// Berth owns the whole file and writes every line as NAME='value'. Compose
// takes single-quoted values literally, so "$" is never treated as a
// variable. The two things single quotes cannot hold safely are a single
// quote and a trailing backslash, so values containing them are refused
// instead of being escaped: Compose versions disagree on the escaping.
package envfile

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// The two names Berth sets itself. They are not secrets.
const (
	AppPort     = "APP_PORT"
	ProjectName = "COMPOSE_PROJECT_NAME"
)

const (
	header   = "# Managed by Berth. Change values with \"berth env\", not by hand.\n"
	maxValue = 32 * 1024
	// MaxFile is the largest .env that Berth writes, and so the largest it
	// reads back.
	MaxFile = 1 << 20
	// MaskMinLength is the shortest value that is masked in logs.
	MaskMinLength = 8
	maskText      = "********"
)

var nameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Reserved reports whether Berth sets this name itself.
func Reserved(name string) bool { return name == AppPort || name == ProjectName }

// CheckName validates a variable name. The error never contains the name.
func CheckName(name string) error {
	if !nameRE.MatchString(name) {
		return errors.New("invalid variable name: use letters, digits and underscores, not starting with a digit")
	}
	return nil
}

// CheckValue validates a value. The error never contains the value.
func CheckValue(v string) error {
	switch {
	case len(v) > maxValue:
		return errors.New("the value is longer than 32 KB")
	case !utf8.ValidString(v):
		return errors.New("the value is not valid UTF-8")
	case strings.Contains(v, "'"):
		return errors.New("the value contains a single quote ('), which cannot be stored safely in .env")
	case strings.HasSuffix(v, `\`):
		return errors.New(`the value ends with a backslash (\), which cannot be stored safely in .env`)
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return errors.New("the value contains a line break or another control character")
		}
	}
	return nil
}

// Format renders the variables, sorted by name. It refuses anything that
// Compose could read back differently.
func Format(vars map[string]string) ([]byte, error) {
	names := Names(vars)
	var b bytes.Buffer
	b.WriteString(header)
	for _, name := range names {
		if err := CheckName(name); err != nil {
			return nil, err
		}
		if err := CheckValue(vars[name]); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		fmt.Fprintf(&b, "%s='%s'\n", name, vars[name])
	}
	if b.Len() > MaxFile {
		return nil, errors.New(".env would be larger than 1 MB; remove values that are no longer needed")
	}
	return b.Bytes(), nil
}

// Parse reads a file written by Format. Errors name the line, never its
// contents, because the contents are secrets.
func Parse(data []byte) (map[string]string, error) {
	vars := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, rest, ok := strings.Cut(line, "=")
		value := strings.TrimSuffix(strings.TrimPrefix(rest, "'"), "'")
		if !ok || CheckName(name) != nil || len(rest) < 2 || len(value) != len(rest)-2 || CheckValue(value) != nil {
			return nil, fmt.Errorf(".env line %d is not in the form NAME='value' that Berth writes", i+1)
		}
		vars[name] = value
	}
	return vars, nil
}

// Names returns the variable names, sorted.
func Names(vars map[string]string) []string {
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ExampleNames returns the variable names listed in a .env.example file, in
// order. It reads loosely: only the names matter.
func ExampleNames(data []byte) []string {
	var names []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		name, _, _ := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if CheckName(name) == nil && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// Missing returns the names from .env.example that have no value on the
// server. APP_PORT and COMPOSE_PROJECT_NAME never count: Berth sets them.
func Missing(example []byte, vars map[string]string) []string {
	var missing []string
	for _, name := range ExampleNames(example) {
		if _, ok := vars[name]; !ok && !Reserved(name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// Masker replaces secret values in text.
type Masker struct{ r *strings.Replacer }

// NewMasker masks every value of 8 or more characters in the given sets of
// variables, except the two that Berth sets itself.
func NewMasker(sets ...map[string]string) *Masker {
	var values []string
	seen := map[string]bool{}
	for _, vars := range sets {
		for name, v := range vars {
			if Reserved(name) || seen[v] || utf8.RuneCountInString(v) < MaskMinLength {
				continue
			}
			seen[v] = true
			values = append(values, v)
		}
	}
	// Longest first, so a value that contains another is masked whole.
	sort.Slice(values, func(i, j int) bool {
		if len(values[i]) != len(values[j]) {
			return len(values[i]) > len(values[j])
		}
		return values[i] < values[j]
	})
	pairs := make([]string, 0, 2*len(values))
	for _, v := range values {
		pairs = append(pairs, v, maskText)
	}
	return &Masker{r: strings.NewReplacer(pairs...)}
}

// Mask returns s with every secret value replaced. A nil Masker changes
// nothing.
func (m *Masker) Mask(s string) string {
	if m == nil {
		return s
	}
	return m.r.Replace(s)
}
