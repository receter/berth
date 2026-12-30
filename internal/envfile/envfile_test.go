package envfile

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Values that Compose must hand to the app unchanged.
var tricky = map[string]string{
	"DOLLAR":    `pa$$word$HOME${X}$(id)`,
	"BACKSLASH": `back\slash\n and "double" # hash`,
	"SPACES":    `  leading and trailing  `,
	"EMPTY":     ``,
	"SHELL":     "x=y;z&|<>`!*?[]{}()~",
	"UNICODE":   `ünï©ode ✓`,
	"PLAIN":     `production`,
}

func TestCheckValue(t *testing.T) {
	for name, v := range tricky {
		if err := CheckValue(v); err != nil {
			t.Errorf("%s: CheckValue failed: %v", name, err)
		}
	}
	bad := map[string]string{
		"single quote":       `it's`,
		"trailing backslash": `end\`,
		"newline":            "a\nb",
		"carriage return":    "a\rb",
		"tab":                "a\tb",
		"nul":                "a\x00b",
		"invalid utf-8":      "a\xffb",
		"too long":           strings.Repeat("x", maxValue+1),
	}
	for name, v := range bad {
		err := CheckValue(v)
		if err == nil {
			t.Errorf("%s: CheckValue accepted the value", name)
		} else if len(v) > 3 && strings.Contains(err.Error(), v) {
			t.Errorf("%s: the error contains the value", name)
		}
	}
}

func TestCheckName(t *testing.T) {
	for _, s := range []string{"A", "APP_PORT", "_x", "lower_case1"} {
		if err := CheckName(s); err != nil {
			t.Errorf("CheckName(%q) failed: %v", s, err)
		}
	}
	for _, s := range []string{"", "1A", "A-B", "A B", "A=B", "A\n", "Ä", "A.B", strings.Repeat("A", 129)} {
		if CheckName(s) == nil {
			t.Errorf("CheckName(%q) passed", s)
		}
	}
}

func TestFormatParseRoundTrip(t *testing.T) {
	data, err := Format(tricky)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, tricky) {
		t.Errorf("round trip changed the values:\n got %q\nwant %q", got, tricky)
	}
	if !strings.Contains(string(data), "\nDOLLAR='pa$$word$HOME${X}$(id)'\n") {
		t.Errorf("values are not single-quoted verbatim:\n%s", data)
	}
}

func TestFormatRefusesUnsafe(t *testing.T) {
	for _, vars := range []map[string]string{
		{"A": "it's"}, {"A": `x\`}, {"A": "a\nB='injected'"}, {"A B": "x"}, {"A\nB": "x"},
	} {
		if data, err := Format(vars); err == nil {
			t.Errorf("Format(%q) = %q; want an error", vars, data)
		}
	}
}

func TestParseRejectsForeignLines(t *testing.T) {
	for _, s := range []string{
		"A=plain\n", "A=\"double\"\n", "A='unterminated\n", "A='a'b'\n",
		"export A='x'\n", "A ='x'\n", "='x'\n", "A='\n", "just text\n", "A='SECRETVALUE\\'\n",
	} {
		vars, err := Parse([]byte(s))
		if err == nil {
			t.Errorf("Parse(%q) = %q; want an error", s, vars)
		} else if strings.Contains(err.Error(), "SECRETVALUE") {
			t.Errorf("Parse(%q): the error leaks the line", s)
		}
	}
	vars, err := Parse([]byte("# comment\n\nA='1'\r\nB=''\n"))
	if err != nil || !reflect.DeepEqual(vars, map[string]string{"A": "1", "B": ""}) {
		t.Errorf("Parse = %q, %v", vars, err)
	}
}

func TestExampleNamesAndMissing(t *testing.T) {
	example := []byte("# Settings\nAPP_PORT=3000\nSESSION_SECRET=\nexport API_KEY=abc\n  SPACED = 1\nnot a name=1\nSESSION_SECRET=again\nBARE\n")
	want := []string{"APP_PORT", "SESSION_SECRET", "API_KEY", "SPACED", "BARE"}
	if got := ExampleNames(example); !reflect.DeepEqual(got, want) {
		t.Errorf("ExampleNames = %q, want %q", got, want)
	}
	missing := Missing(example, map[string]string{"API_KEY": "", "OTHER": "x"})
	if want := []string{"SESSION_SECRET", "SPACED", "BARE"}; !reflect.DeepEqual(missing, want) {
		t.Errorf("Missing = %q, want %q", missing, want)
	}
	if got := Missing(nil, nil); got != nil {
		t.Errorf("Missing(nil) = %q", got)
	}
}

func TestMasker(t *testing.T) {
	m := NewMasker(map[string]string{
		"SECRET":    "hunter2hunter2",
		"LONGER":    "hunter2hunter2-and-more",
		"SHORT":     "1234567",
		"EIGHT":     "12345678",
		"UMLAUTS":   "äöüäöüä", // 7 characters, 14 bytes
		ProjectName: "troopers-app",
		AppPort:     "20000",
	})
	in := "a hunter2hunter2-and-more b hunter2hunter2 c 1234567 d 123456789 e äöüäöüä f troopers-app"
	want := "a ******** b ******** c 1234567 d ********9 e äöüäöüä f troopers-app"
	if got := m.Mask(in); got != want {
		t.Errorf("Mask:\n got %q\nwant %q", got, want)
	}
	var none *Masker
	if got := none.Mask("x"); got != "x" {
		t.Errorf("nil Masker changed the text")
	}
	// Several sets: the values in .env and the ones the app was started with.
	both := NewMasker(map[string]string{"TOKEN": "new-token-value"}, map[string]string{"TOKEN": "old-token-value", ProjectName: "troopers-app"})
	if got := both.Mask("old-token-value new-token-value troopers-app"); got != "******** ******** troopers-app" {
		t.Errorf("Mask over two sets = %q", got)
	}
	if got := NewMasker(nil).Mask("x"); got != "x" {
		t.Errorf("empty Masker changed the text")
	}
}

// TestComposeReadsValuesVerbatim checks the quoting against the real Compose
// parser, both for ${VAR} in compose.yml and for env_file. It is skipped
// where Docker Compose is not installed.
func TestComposeReadsValuesVerbatim(t *testing.T) {
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose is not available")
	}
	dir := t.TempDir()
	vars := map[string]string{AppPort: "20000", ProjectName: "berth-envfile-test"}
	for k, v := range tricky {
		vars[k] = v
	}
	data, err := Format(vars)
	if err != nil {
		t.Fatal(err)
	}
	compose := "name: ignored\nservices:\n  app:\n    image: busybox\n    env_file: .env\n    ports:\n      - \"127.0.0.1:${APP_PORT}:3000\"\n"
	for name, content := range map[string][]byte{".env": data, "compose.yml": []byte(compose)} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// --no-interpolate would skip .env; instead undo the "$$" that config
	// prints for a literal "$".
	cmd := exec.Command("docker", "compose", "-f", "compose.yml", "config", "--format", "json")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker compose config failed: %v", err)
	}
	var model struct {
		Name     string
		Services map[string]struct {
			Environment map[string]string
			Ports       []struct{ Published string }
		}
	}
	if err := json.Unmarshal(out, &model); err != nil {
		t.Fatal(err)
	}
	if model.Name != "berth-envfile-test" {
		t.Errorf("project name = %q; COMPOSE_PROJECT_NAME in .env must win over name: in compose.yml", model.Name)
	}
	app := model.Services["app"]
	if len(app.Ports) != 1 || app.Ports[0].Published != "20000" {
		t.Errorf("ports = %+v; want APP_PORT from .env", app.Ports)
	}
	for k, want := range tricky {
		if got := strings.ReplaceAll(app.Environment[k], "$$", "$"); got != want {
			t.Errorf("%s: Compose read %q, want %q", k, got, want)
		}
	}
}

// The whole file has a limit too, so that what is written can be read back.
func TestFormatRefusesAFileThatIsTooLarge(t *testing.T) {
	vars := map[string]string{}
	value := strings.Repeat("v", 32*1024)
	for i := 0; i < 31; i++ {
		vars[fmt.Sprintf("NAME_%d", i)] = value
	}
	if data, err := Format(vars); err != nil || len(data) > MaxFile {
		t.Fatalf("Format of 31 long values: %d bytes, %v", len(data), err)
	}
	vars["ONE_MORE"] = value
	if _, err := Format(vars); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("Format of 32 long values: %v", err)
	}
}
