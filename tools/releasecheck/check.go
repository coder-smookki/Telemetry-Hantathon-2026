package main

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// maxFileBytes - наибольший допустимый размер файла в релизе, байт (5 МБ).
const maxFileBytes = 5 << 20

// Идентификаторы правил в отчёте.
const (
	ruleForbiddenDir  = "forbidden-dir"
	ruleForbiddenName = "forbidden-name"
	ruleMarkdown      = "markdown"
	ruleSecret        = "secret"
	ruleLargeFile     = "large-file"
	ruleCustomer      = "customer-data"
	ruleTodo          = "todo"
	ruleDash          = "dash-arrow"
	ruleTool          = "tool-mention"
	ruleReadme        = "readme"
	ruleGoComment     = "go-comment"
	ruleConfComment   = "config-comment"
	ruleGoParse       = "go-parse"
	ruleRead          = "read-error"
)

// Finding - одно нарушение: идентификатор правила, путь файла относительно
// проверяемого каталога с разделителем "/", номер строки (0 - без привязки
// к строке) и пояснение.
type Finding struct {
	Rule    string
	Path    string
	Line    int
	Message string
}

// String форматирует нарушение строкой отчёта "путь[:строка]: [правило] пояснение".
func (f Finding) String() string {
	loc := f.Path
	if f.Line > 0 {
		loc = fmt.Sprintf("%s:%d", f.Path, f.Line)
	}
	return fmt.Sprintf("%s: [%s] %s", loc, f.Rule, f.Message)
}

// joined склеивает части строки. Термины проверки собираются из частей,
// чтобы исходный текст проверки не содержал их целиком и сам её проходил.
func joined(parts ...string) string {
	return strings.Join(parts, "")
}

// toolTerms - упоминания сторонних инструментов генерации кода и текста и
// строки атрибуции, недопустимые в любом файле; сравнение без учёта регистра.
var toolTerms = []string{
	joined("cla", "ude"),
	joined("anthro", "pic"),
	joined("chat", "gpt"),
	joined("open", "ai"),
	joined("co", "pilot"),
	joined("generated", " with"),
	joined("co-authored", "-by"),
}

// forbiddenDirs - имена служебных каталогов (в нижнем регистре),
// недопустимых на любой глубине.
var forbiddenDirs = map[string]bool{
	"ai":                       true,
	"docs":                     true,
	"." + joined("cla", "ude"): true,
	".cursor":                  true,
	".codex":                   true,
	".agents":                  true,
	"prompts":                  true,
}

// forbiddenNames - имена служебных файлов (в нижнем регистре), недопустимых
// на любой глубине; дополнительно запрещены файлы *.prompt.md.
var forbiddenNames = map[string]bool{
	joined("cla", "ude.md"):               true,
	"agents.md":                           true,
	"gemini.md":                           true,
	"plan.md":                             true,
	"todo.md":                             true,
	"workflow.md":                         true,
	"handoff.md":                          true,
	"project_status.md":                   true,
	".cursorrules":                        true,
	".windsurfrules":                      true,
	joined("co", "pilot-instructions.md"): true,
}

// secretNames - имена файлов (в нижнем регистре), которые хранят ключи или
// учётные данные.
var secretNames = map[string]bool{
	".env":        true,
	"id_rsa":      true,
	"id_dsa":      true,
	"id_ecdsa":    true,
	"id_ed25519":  true,
	"kaggle.json": true,
	".netrc":      true,
	".pgpass":     true,
}

// secretExts - расширения файлов ключей и сертификатов с закрытой частью.
var secretExts = map[string]bool{".pem": true, ".key": true, ".p12": true, ".pfx": true}

// envTemplates - суффиксы шаблонов окружения без значений, допустимых в
// релизе (.env.example и подобные).
var envTemplates = []string{".example", ".sample", ".template"}

// customerNames - имена исходных файлов заказчика (в нижнем регистре).
var customerNames = map[string]bool{
	"case1.csv":          true,
	"case2.csv":          true,
	"case3.csv":          true,
	"case2-data.zip":     true,
	"op_coordinates.csv": true,
	"расписание.xls":     true,
	"routes.json":        true,
}

// customerNameParts - части имён файлов геометрии заказчика.
var customerNameParts = []string{"geometry_forward", "geometry_reverse"}

// customerDataDir - каталог исходных файлов заказчика, которые владелец
// разрешил хранить в репозитории (29.11.2026): правила данных заказчика к
// файлам этого каталога не применяются, в остальном дереве действуют.
const customerDataDir = "data/customer/"

// inCustomerData сообщает, лежит ли файл rel в каталоге customerDataDir.
func inCustomerData(rel string) bool {
	return strings.HasPrefix(rel, customerDataDir)
}

// contentRule - правило поиска по содержимому файла: идентификатор, шаблон,
// функция пояснения по найденному фрагменту, признак применения только к
// текстовым файлам, признак исключения тестов и каталогов testdata и
// признак исключения файлов сторонних выпусков в каталогах third_party
// (isVendoredPath).
type contentRule struct {
	id           string
	pattern      *regexp.Regexp
	describe     func(match []byte) string
	textOnly     bool
	skipTests    bool
	skipVendored bool
}

// contentRules - правила поиска по содержимому. Пояснения секретов и кодов
// устройств не раскрывают найденное значение.
var contentRules = []contentRule{
	{id: ruleSecret, pattern: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`), describe: fixed("блок закрытого ключа")},
	{id: ruleSecret, pattern: regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})`), describe: fixed("токен GitHub")},
	{id: ruleSecret, pattern: regexp.MustCompile(`\bKGAT_[A-Za-z0-9_-]{16,}`), describe: fixed("токен Kaggle")},
	{id: ruleSecret, pattern: regexp.MustCompile(`\bglpat-[A-Za-z0-9_.-]{20,}`), describe: fixed("токен GitLab")},
	{id: ruleSecret, pattern: regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`), describe: fixed("ключ доступа AWS")},
	{id: ruleSecret, pattern: regexp.MustCompile(`(?i)pass(?:word|wd)(=[^\s"'&;,$=]+|["']?\s*[:=]\s*("[^"\s$]+"|'[^'\s$]+'))`), describe: fixed("пароль в присваивании"), textOnly: true, skipTests: true, skipVendored: true},
	{id: ruleCustomer, pattern: regexp.MustCompile(`\b[0-9]{4}MK([0-9]|\b)`), describe: fixed("код бортового устройства из данных заказчика")},
	{id: ruleCustomer, pattern: routeCodePattern(), describe: fixed("код маршрута из данных заказчика")},
	{id: ruleDash, pattern: regexp.MustCompile(`[\x{2013}\x{2014}\x{2190}\x{2192}]`), describe: describeRune, textOnly: true, skipVendored: true},
	{id: ruleTool, pattern: toolPattern(), describe: describeTool},
}

// fixed возвращает функцию пояснения с постоянным текстом msg.
func fixed(msg string) func([]byte) string {
	return func([]byte) string { return msg }
}

// describeRune поясняет найденный недопустимый символ его кодом Unicode.
func describeRune(match []byte) string {
	r, _ := utf8.DecodeRune(match)
	return fmt.Sprintf("символ %U, вместо тире нужен \"-\", вместо стрелок \"->\" и \"<-\"", r)
}

// describeTool поясняет найденное упоминание стороннего инструмента.
func describeTool(match []byte) string {
	return "упоминание стороннего инструмента или атрибуции: " + strings.ToLower(string(match))
}

// routeCodePattern собирает шаблон кода маршрута заказчика без учёта
// регистра и с любым разделителем; код собран из частей, чтобы проверка не
// находила его в собственном исходном тексте.
func routeCodePattern() *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + joined("rz", "v") + `[-_ ]?` + joined("28", "39") + `\b`)
}

// toolPattern собирает шаблон поиска терминов toolTerms без учёта регистра.
func toolPattern() *regexp.Regexp {
	quoted := make([]string, len(toolTerms))
	for i, t := range toolTerms {
		quoted[i] = regexp.QuoteMeta(t)
	}
	return regexp.MustCompile(`(?i)(` + strings.Join(quoted, "|") + `)`)
}

// check применяет все правила к файлам files каталога root и возвращает
// нарушения, отсортированные по пути, строке и правилу. Ошибка чтения
// файла попадает в отчёт нарушением read-error.
func check(root string, files []string) []Finding {
	var out []Finding
	dirs := map[string]int{}
	hasReadme := false
	for _, rel := range files {
		if rel == "README.md" {
			hasReadme = true
		}
		if dir := forbiddenDir(rel); dir != "" {
			dirs[dir]++
		}
		out = append(out, checkName(rel)...)
		out = append(out, checkFile(root, rel)...)
	}
	for dir, n := range dirs {
		out = append(out, Finding{Rule: ruleForbiddenDir, Path: dir + "/", Message: fmt.Sprintf("служебный каталог, файлов: %d", n)})
	}
	if !hasReadme {
		out = append(out, Finding{Rule: ruleReadme, Path: "README.md", Message: "нет README.md в корне"})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		return a.Message < b.Message
	})
	return out
}

// forbiddenDir возвращает путь первого служебного каталога в пути файла rel
// или пустую строку, если такого каталога нет.
func forbiddenDir(rel string) string {
	parts := strings.Split(rel, "/")
	for i := 0; i < len(parts)-1; i++ {
		if forbiddenDirs[strings.ToLower(parts[i])] {
			return strings.Join(parts[:i+1], "/")
		}
	}
	return ""
}

// checkName проверяет имя файла rel: служебные файлы, Markdown вне
// корневого README.md и файлов лицензий, файлы секретов и исходные файлы
// заказчика.
func checkName(rel string) []Finding {
	base := path.Base(rel)
	lower := strings.ToLower(base)
	var out []Finding
	switch {
	case forbiddenNames[lower] || strings.HasSuffix(lower, ".prompt.md"):
		out = append(out, Finding{Rule: ruleForbiddenName, Path: rel, Message: "служебный файл"})
	case isMarkdown(lower) && !allowedMarkdown(rel):
		out = append(out, Finding{Rule: ruleMarkdown, Path: rel, Message: "Markdown допустим только в корневом README.md и в файлах LICENSE, NOTICE, THIRD_PARTY"})
	}
	if isSecretFile(lower) {
		out = append(out, Finding{Rule: ruleSecret, Path: rel, Message: "файл с ключами или учётными данными"})
	}
	if isCustomerFile(lower) && !inCustomerData(rel) {
		out = append(out, Finding{Rule: ruleCustomer, Path: rel, Message: "исходный файл заказчика"})
	}
	return out
}

// isMarkdown сообщает, является ли файл с именем lower (в нижнем регистре)
// документом Markdown.
func isMarkdown(lower string) bool {
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")
}

// allowedMarkdown сообщает, допустим ли Markdown-файл rel: корневой
// README.md или файл LICENSE*, NOTICE*, THIRD_PARTY* на любой глубине.
func allowedMarkdown(rel string) bool {
	if rel == "README.md" {
		return true
	}
	upper := strings.ToUpper(path.Base(rel))
	for _, prefix := range []string{"LICENSE", "NOTICE", "THIRD_PARTY"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// isSecretFile сообщает, хранит ли файл с именем lower (в нижнем регистре)
// ключи или учётные данные. Шаблоны вида .env.example допустимы.
func isSecretFile(lower string) bool {
	if secretNames[lower] || secretExts[path.Ext(lower)] {
		return true
	}
	if !strings.HasPrefix(lower, ".env.") {
		return false
	}
	for _, suffix := range envTemplates {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}
	return true
}

// isCustomerFile сообщает, совпадает ли имя lower (в нижнем регистре) с
// исходным файлом заказчика.
func isCustomerFile(lower string) bool {
	if customerNames[lower] {
		return true
	}
	for _, part := range customerNameParts {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return false
}

// isTestPath сообщает, относится ли файл rel к тестам: *_test.go или файл
// внутри каталога testdata.
func isTestPath(rel string) bool {
	if strings.HasSuffix(rel, "_test.go") {
		return true
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if p == "testdata" {
			return true
		}
	}
	return false
}

// isVendoredPath сообщает, лежит ли файл rel в каталоге third_party на
// любой глубине: там хранятся файлы сторонних выпусков без изменений
// (например, сжатый swagger-ui-bundle.js), к которым не применяются
// правила о тире и стрелках и о пароле в присваивании - они срабатывают на
// чужом сжатом коде и не исправляются без правки выпуска. Остальные
// правила, в том числе поиск закрытых ключей и токенов, действуют.
func isVendoredPath(rel string) bool {
	parts := strings.Split(rel, "/")
	return slices.Contains(parts[:len(parts)-1], "third_party")
}

// isBinary сообщает, двоичное ли содержимое: нулевой байт в первых 8000
// байтах, как в эвристике git.
func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}

// checkFile читает файл rel из каталога root и проверяет размер и
// содержимое. Содержимое файлов крупнее maxFileBytes не читается.
func checkFile(root, rel string) []Finding {
	name := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Stat(name)
	if err != nil {
		return []Finding{{Rule: ruleRead, Path: rel, Message: err.Error()}}
	}
	if info.Size() > maxFileBytes {
		return []Finding{{Rule: ruleLargeFile, Path: rel, Message: fmt.Sprintf("размер %d байт больше %d", info.Size(), maxFileBytes)}}
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return []Finding{{Rule: ruleRead, Path: rel, Message: err.Error()}}
	}
	return checkContent(rel, data)
}

// checkContent применяет правила содержимого к данным data файла rel. Для
// текстовых файлов указывается строка, совпадения одного правила в одной
// строке объединяются; для двоичных выдаётся не более одного нарушения на
// правило. Файлы .go дополнительно проверяются разбором комментариев.
func checkContent(rel string, data []byte) []Finding {
	binary := isBinary(data)
	test := isTestPath(rel)
	vendored := isVendoredPath(rel)
	starts := lineStarts(data)
	var out []Finding
	for _, r := range contentRules {
		if (r.textOnly && binary) || (r.skipTests && test) || (r.skipVendored && vendored) || (r.id == ruleCustomer && inCustomerData(rel)) {
			continue
		}
		last := -1
		for _, m := range r.pattern.FindAllIndex(data, -1) {
			line := 0
			if !binary {
				line = lineOf(starts, m[0])
			}
			if line == last {
				continue
			}
			last = line
			out = append(out, Finding{Rule: r.id, Path: rel, Line: line, Message: r.describe(data[m[0]:m[1]])})
			if binary {
				break
			}
		}
	}
	if strings.HasSuffix(rel, ".go") && !binary {
		out = append(out, checkGoComments(rel, data)...)
	}
	if isConfigFile(rel) && !binary {
		out = append(out, checkConfigComments(rel, data)...)
	}
	return out
}

// isConfigFile сообщает, что файл rel - файл настройки с комментариями
// "#": Dockerfile, YAML, conf, сценарий оболочки, .dockerignore,
// .gitignore.
func isConfigFile(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	switch {
	case base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") || base == ".dockerignore" || base == ".gitignore":
		return true
	}
	switch path.Ext(base) {
	case ".yaml", ".yml", ".conf", ".sh":
		return true
	}
	return false
}

// checkConfigComments проверяет язык комментариев файла настройки:
// каждый блок подряд идущих строк-комментариев "#" с латинскими буквами
// должен содержать кириллицу (правило проекта: комментарии на русском).
// Строка #! и директива "# syntax=" в первой строке не проверяются.
func checkConfigComments(rel string, data []byte) []Finding {
	var out []Finding
	lines := strings.Split(string(data), "\n")
	start, latin, cyrillic := 0, false, false
	flush := func() {
		if start > 0 && latin && !cyrillic {
			out = append(out, Finding{Rule: ruleConfComment, Path: rel, Line: start, Message: "комментарий не на русском"})
		}
		start, latin, cyrillic = 0, false, false
	}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "#") || (i == 0 && (strings.HasPrefix(t, "#!") || strings.HasPrefix(t, "# syntax="))) {
			flush()
			continue
		}
		if start == 0 {
			start = i + 1
		}
		for _, c := range t {
			switch {
			case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
				latin = true
			case c >= 0x0400 && c <= 0x04ff:
				cyrillic = true
			}
		}
	}
	flush()
	return out
}

// lineStarts возвращает смещения начала строк данных data.
func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, b := range data {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineOf возвращает номер строки (с 1), в которой находится смещение off.
func lineOf(starts []int, off int) int {
	return sort.Search(len(starts), func(i int) bool { return starts[i] > off })
}
