package main

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// cleanGo - исходный текст Go, в котором есть только допустимые комментарии.
const cleanGo = `//go:build !windows

// Команда example печатает предел.
package main

import "fmt"

// Limit - предел.
const Limit = 3

// Point - точка.
type Point struct {
	// X - координата.
	X int
}

// Store - хранилище.
type Store interface {
	// Get возвращает значение.
	Get() int
}

//go:generate echo ok

// main печатает предел.
func main() {
	fmt.Println(Limit, Point{X: 1})
}
`

// writeTree создаёт в каталоге dir файлы files (путь через "/" -> содержимое).
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// checkTree записывает files во временный каталог и проверяет его обходом
// без git.
func checkTree(t *testing.T, files map[string]string) []Finding {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	list, mode, _, err := listFiles(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if mode != "walk" {
		t.Fatalf("способ получения списка %q, ожидался walk", mode)
	}
	return check(dir, list)
}

// hasFinding сообщает, есть ли среди got нарушение правила rule для пути p.
func hasFinding(got []Finding, rule, p string) bool {
	return slices.ContainsFunc(got, func(f Finding) bool { return f.Rule == rule && f.Path == p })
}

func TestRules(t *testing.T) {
	goFile := func(body string) string {
		return "// Package x - пример.\npackage x\n\n" + body
	}
	tests := []struct {
		name     string
		files    map[string]string
		wantRule string
		wantPath string
	}{
		{"docs dir", map[string]string{"docs/a.txt": "x"}, ruleForbiddenDir, "docs/"},
		{"ai dir", map[string]string{"ai/r.txt": "x"}, ruleForbiddenDir, "ai/"},
		{"nested prompts dir", map[string]string{"internal/prompts/p.txt": "x"}, ruleForbiddenDir, "internal/prompts/"},
		{"tool config dir", map[string]string{"." + toolTerms[0] + "/settings.json": "{}"}, ruleForbiddenDir, "." + toolTerms[0] + "/"},
		{"cursor dir", map[string]string{".cursor/rules": "x"}, ruleForbiddenDir, ".cursor/"},
		{"agents file", map[string]string{"AGENTS.md": "x"}, ruleForbiddenName, "AGENTS.md"},
		{"tool instructions file", map[string]string{strings.ToUpper(toolTerms[0]) + ".md": "x"}, ruleForbiddenName, strings.ToUpper(toolTerms[0]) + ".md"},
		{"prompt file", map[string]string{"x/review.prompt.md": "x"}, ruleForbiddenName, "x/review.prompt.md"},
		{"windsurf rules", map[string]string{".windsurfrules": "x"}, ruleForbiddenName, ".windsurfrules"},
		{"nested readme", map[string]string{"internal/README.md": "x"}, ruleMarkdown, "internal/README.md"},
		{"notes markdown", map[string]string{"notes.md": "x"}, ruleMarkdown, "notes.md"},
		{"private key", map[string]string{"k.txt": "-----BEGIN " + "OPENSSH PRIVATE KEY-----\n"}, ruleSecret, "k.txt"},
		{"github token", map[string]string{"t.txt": "token: gh" + "p_" + strings.Repeat("a", 36)}, ruleSecret, "t.txt"},
		{"github pat", map[string]string{"t.txt": "github" + "_pat_" + strings.Repeat("b", 40)}, ruleSecret, "t.txt"},
		{"kaggle token", map[string]string{"t.txt": "KG" + "AT_" + strings.Repeat("c", 32)}, ruleSecret, "t.txt"},
		{"gitlab token", map[string]string{"t.txt": "gl" + "pat-" + strings.Repeat("d", 20)}, ruleSecret, "t.txt"},
		{"aws key", map[string]string{"t.txt": "AK" + "IA" + strings.Repeat("E", 16)}, ruleSecret, "t.txt"},
		{"password in dsn", map[string]string{"cfg.go": goFile("const dsn = \"host=db " + "pass" + "word=hunter2\"\n")}, ruleSecret, "cfg.go"},
		{"quoted password", map[string]string{"app.yaml": "pass" + "word: \"hunter2\"\n"}, ruleSecret, "app.yaml"},
		{"env file", map[string]string{".env": "A=1\n"}, ruleSecret, ".env"},
		{"env local file", map[string]string{"cmd/.env.local": "A=1\n"}, ruleSecret, "cmd/.env.local"},
		{"pem file", map[string]string{"keys/server.pem": "x"}, ruleSecret, "keys/server.pem"},
		{"large file", map[string]string{"big.bin": strings.Repeat("a", maxFileBytes+1)}, ruleLargeFile, "big.bin"},
		{"customer csv", map[string]string{"data/case1.csv": "x"}, ruleCustomer, "data/case1.csv"},
		{"customer geometry", map[string]string{"geometry_forward (LINESTRING).json": "x"}, ruleCustomer, "geometry_forward (LINESTRING).json"},
		{"customer schedule", map[string]string{"Расписание.xls": "x"}, ruleCustomer, "Расписание.xls"},
		{"customer routes", map[string]string{"sim/routes.json": "{}"}, ruleCustomer, "sim/routes.json"},
		{"device code", map[string]string{"t.csv": "1403" + "MK1,60.1,69.0\n"}, ruleCustomer, "t.csv"},
		{"route code", map[string]string{"store_test.go": `PatternID: "` + "RZ" + "V-28" + "39-2-forward" + `"`}, ruleCustomer, "store_test.go"},
		{"english config comment", map[string]string{"deploy/compose.yaml": "name: x\n# Ports are bound to\n# 127.0.0.1 only.\nservices: {}\n"}, ruleConfComment, "deploy/compose.yaml"},
		{"english dockerfile comment", map[string]string{"Dockerfile": "# syntax=docker/dockerfile:1\n\n# Base images are pinned.\nFROM scratch\n"}, ruleConfComment, "Dockerfile"},
		{"em dash", map[string]string{"a.txt": "a \u2014 b"}, ruleDash, "a.txt"},
		{"en dash", map[string]string{"a.txt": "5\u201330"}, ruleDash, "a.txt"},
		{"right arrow", map[string]string{"a.txt": "a \u2192 b"}, ruleDash, "a.txt"},
		{"left arrow", map[string]string{"a.go": goFile("// F - a \u2190 b.\nfunc F() {}\n")}, ruleDash, "a.go"},
		{"tool mention", map[string]string{"a.txt": "made by " + strings.ToUpper(toolTerms[0])}, ruleTool, "a.txt"},
		{"tool mention in binary", map[string]string{"img.png": "\x00\x01" + toolTerms[3]}, ruleTool, "img.png"},
		{"attribution trailer", map[string]string{"a.txt": "Co-Authored" + "-By: x"}, ruleTool, "a.txt"},
		{"generated footer", map[string]string{"a.txt": "Generated" + " with x"}, ruleTool, "a.txt"},
		{"unfinished mark", map[string]string{"x.go": goFile("// F - функция. " + "TO" + "DO" + " доделать.\nfunc F() {}\n")}, ruleTodo, "x.go"},
		{"fix mark in body", map[string]string{"x.go": goFile("// F - функция.\nfunc F() {\n\t// " + "FIX" + "ME\n}\n")}, ruleTodo, "x.go"},
		{"comment in body", map[string]string{"x.go": goFile("// F - функция.\nfunc F() {\n\t// шаг\n}\n")}, ruleGoComment, "x.go"},
		{"go parse error", map[string]string{"x.go": "package"}, ruleGoParse, "x.go"},
		{"missing readme", map[string]string{"main.go": cleanGo}, ruleReadme, "README.md"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{"README.md": "# Проект\n"}
			if tt.wantRule == ruleReadme {
				files = map[string]string{}
			}
			maps.Copy(files, tt.files)
			got := checkTree(t, files)
			if !hasFinding(got, tt.wantRule, tt.wantPath) {
				t.Fatalf("нет нарушения %s для %s, получено: %v", tt.wantRule, tt.wantPath, got)
			}
		})
	}
}

// TestVendoredThirdParty проверяет исключение файлов сторонних выпусков в
// каталогах third_party: тире, стрелки и «пароль в присваивании» в них не
// нарушения, закрытый ключ - нарушение; в других каталогах и в файле с
// похожим именем правила действуют.
func TestVendoredThirdParty(t *testing.T) {
	arrow := "a \u2192 b; password=\"abc\"\n"
	got := checkTree(t, map[string]string{
		"README.md":                      "# x\n",
		"api/third_party/lib/bundle.js":  arrow,
		"api/third_party/lib/key.pem.js": "-----BEGIN " + "PRIVATE KEY-----\n",
		"api/thirdparty/lib/bundle.js":   arrow,
		"third_party.js":                 arrow,
	})
	for _, f := range got {
		if f.Path == "api/third_party/lib/bundle.js" {
			t.Errorf("vendored file reported: %v", f)
		}
	}
	for _, want := range []struct{ rule, path string }{
		{ruleSecret, "api/third_party/lib/key.pem.js"},
		{ruleDash, "api/thirdparty/lib/bundle.js"},
		{ruleSecret, "api/thirdparty/lib/bundle.js"},
		{ruleDash, "third_party.js"},
	} {
		if !hasFinding(got, want.rule, want.path) {
			t.Errorf("no %s finding for %s in %v", want.rule, want.path, got)
		}
	}
}

func TestCustomerDataDir(t *testing.T) {
	got := checkTree(t, map[string]string{
		"README.md":               "# Проект\n",
		"data/customer/case1.csv": "DeviceCode\n1403" + "MK1,60.1,69.0\n",
		"data/customer/geometry_forward (LINESTRING).json": "LINESTRING (69 61, 69.1 61.1)\n",
		"data/customer/Расписание.xls":                     "x",
		"data/customer/prepared/trips.json":                `{"route": "RZ` + `V-28` + `39-2-forward"}`,
		"internal/x/case2.csv":                             "x",
	})
	for _, f := range got {
		if f.Rule == ruleCustomer && strings.HasPrefix(f.Path, customerDataDir) {
			t.Fatalf("файл каталога данных заказчика не должен нарушать правила: %v", f)
		}
	}
	if !hasFinding(got, ruleCustomer, "internal/x/case2.csv") {
		t.Fatalf("файл заказчика вне каталога данных должен нарушать правило, получено: %v", got)
	}
}

func TestCleanTree(t *testing.T) {
	got := checkTree(t, map[string]string{
		"README.md":                "# Проект\n\nСборка: make build -> bin/, шаг 5-30 с.\n",
		"LICENSE.md":               "Все права защищены.\n",
		"go.mod":                   "module example\n\ngo 1.27\n",
		"main.go":                  cleanGo,
		"main_test.go":             "package main\n\nconst dsn = \"host=db " + "pass" + "word=test\"\n",
		"testdata/config.ini":      "pass" + "word=example\n",
		".env.example":             "TOKEN=\n",
		"assets/logo.svg":          "<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>\n",
		".github/workflows/ci.yml": "name: CI\non: [push, pull_request]\n",
		"internal/api/doc.go":      "// Package api - пример.\npackage api\n\n// Env - ключ окружения.\nconst Env = \"DB_PASSWORD\"\n",
		"internal/api/auth.go":     "package api\n\n// Check сравнивает пароль.\nfunc Check(password string) bool {\n\treturn password == \"\" || password != Env\n}\n",
	})
	if len(got) != 0 {
		t.Fatalf("ожидалось отсутствие нарушений, получено: %v", got)
	}
}

func TestGoComments(t *testing.T) {
	tests := []struct {
		name  string
		src   string
		rule  string
		lines []int
	}{
		{"doc comments only", cleanGo, ruleGoComment, nil},
		{"trailing comment", "// Package p - пример.\npackage p\n\n// A - число.\nvar A = 1 // единица\n", ruleGoComment, []int{5}},
		{"comment in body", "package p\n\n// F - функция.\nfunc F() {\n\t// шаг\n}\n", ruleGoComment, []int{5}},
		{"free floating comment", "package p\n\n// отдельно\n\n// F - функция.\nfunc F() {}\n", ruleGoComment, []int{3}},
		{"local type field doc", "package p\n\n// F - функция.\nfunc F() {\n\ttype t struct {\n\t\t// x - поле.\n\t\tx int\n\t}\n\t_ = t{}\n}\n", ruleGoComment, []int{6}},
		{"comment in function literal", "package p\n\n// F - значение.\nvar F = func() {\n\t/* шаг */\n}\n", ruleGoComment, []int{5}},
		{"directive in body", "package p\n\n// F - функция.\nfunc F() {\n\t//go:generate echo\n}\n", ruleGoComment, nil},
		{"import comment", "package p\n\nimport (\n\t// fmt - вывод.\n\t\"fmt\"\n)\n\n// F - функция.\nfunc F() { fmt.Println() }\n", ruleGoComment, []int{4}},
		{"grouped const docs", "package p\n\n// Пределы.\nconst (\n\t// A - первый.\n\tA = 1\n\t// B - второй.\n\tB = 2\n)\n", ruleGoComment, nil},
		{"other directive", "package p\n\n//go:noinline\nfunc f() {}\n", ruleGoComment, nil},
		{"other directive outside doc", "package p\n\n//go:linkname x y\n\n// F - функция.\nfunc F() {}\n", ruleGoComment, []int{3}},
		{"unfinished marks", "package p\n\n// F - функция, " + "TO" + "DO.\nfunc F() {\n\t// " + "FIX" + "ME\n}\n", ruleTodo, []int{3, 5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var lines []int
			for _, f := range checkGoComments("p.go", []byte(tt.src)) {
				if f.Rule == tt.rule {
					lines = append(lines, f.Line)
				}
			}
			if !slices.Equal(lines, tt.lines) {
				t.Fatalf("строки %v, ожидались %v", lines, tt.lines)
			}
		})
	}
}

func TestContentLines(t *testing.T) {
	data := []byte("ok\na \u2014 b \u2014 c\nok\n\u2192\n")
	var lines []int
	for _, f := range checkContent("a.txt", data) {
		lines = append(lines, f.Line)
	}
	if want := []int{2, 4}; !slices.Equal(lines, want) {
		t.Fatalf("строки %v, ожидались %v", lines, want)
	}
}

func TestWalkSkipsGitDir(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{".git/config": "x", "sub/.git": "gitdir: x", "a/b.txt": "x", "README.md": "x"})
	got, mode, _, err := listFiles(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"README.md", "a/b.txt"}; mode != "walk" || !slices.Equal(got, want) {
		t.Fatalf("получено %v (%s), ожидалось %v (walk)", got, mode, want)
	}
}

// TestWalkSkipsBuildDirs проверяет обход без git: каталоги node_modules на
// любой глубине и каталоги сборки из .gitignore корня не проверяются и
// считаются отдельно, поэтому длинное тире в исходнике web/src не теряется
// среди тысяч находок в зависимостях и сборке.
func TestWalkSkipsBuildDirs(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		".gitignore":                     "/bin/\n/web/dist/\n*.test\n!keep/\n",
		"web/node_modules/pkg/index.js":  "// \u2014 dependency",
		"web/node_modules/pkg/README.md": "x",
		"web/dist/assets/index.js":       "x \u2014",
		"bin/transitlab-api":             "binary",
		"web/src/screens/Trips.tsx":      "export const a = '\u2014';\n",
		"other/node_modules/lib/x.md":    "x",
		"web/distribution/notes.txt":     "plain",
	})
	got, mode, skipped, err := listFiles(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".gitignore", "web/distribution/notes.txt", "web/src/screens/Trips.tsx"}
	if mode != "walk" || !slices.Equal(got, want) || skipped != 5 {
		t.Fatalf("получено %v (%s, пропущено %d), ожидалось %v и 5 пропущенных", got, mode, skipped, want)
	}
	var out strings.Builder
	n, err := run(dir, false, &out)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 || !strings.Contains(out.String(), "web/src/screens/Trips.tsx") || strings.Contains(out.String(), "node_modules/pkg") || !strings.Contains(out.String(), "пропущено файлов в каталогах сборки") {
		t.Fatalf("отчёт:\n%s", out.String())
	}
}

func TestGitListing(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git не найден")
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		".gitignore":     "/bin/\n.env\n",
		"README.md":      "x",
		"bin/tool":       "x",
		"bin/forced.txt": "x",
		".env":           "A=1\n",
		"new.txt":        "x",
	})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-f", "bin/forced.txt"}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	got, mode, _, err := listFiles(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".gitignore", "README.md", "bin/forced.txt", "new.txt"}; mode != "git" || !slices.Equal(got, want) {
		t.Fatalf("получено %v (%s), ожидалось %v (git)", got, mode, want)
	}
}

func TestRunReport(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"README.md": "x", "notes.md": "x"})
	var buf bytes.Buffer
	n, err := run(dir, false, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || !strings.Contains(buf.String(), "notes.md: ["+ruleMarkdown+"]") || !strings.Contains(buf.String(), "нарушений: 1") {
		t.Fatalf("нарушений %d, отчёт:\n%s", n, buf.String())
	}
	if _, err := run(filepath.Join(dir, "missing"), false, &buf); err == nil {
		t.Fatal("ожидалась ошибка для несуществующего каталога")
	}
	if _, err := run(filepath.Join(dir, "README.md"), false, &buf); err == nil {
		t.Fatal("ожидалась ошибка для файла вместо каталога")
	}
}

func TestOwnSourcePasses(t *testing.T) {
	files, _, _, err := listFiles(".", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range check(".", files) {
		if f.Rule != ruleReadme {
			t.Errorf("исходный код проверки нарушает правило: %v", f)
		}
	}
}
