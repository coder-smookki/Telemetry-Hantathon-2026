package main

import (
	"bufio"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// listFiles возвращает отсортированные пути обычных файлов каталога root
// относительно root с разделителем "/". При useGit и root внутри рабочего
// дерева git список берётся из git ls-files: отслеживаемые файлы и
// неотслеживаемые, не попавшие под .gitignore, то есть всё, что уйдёт в
// коммит. Иначе обходится весь каталог, кроме .git, каталогов node_modules
// и каталогов сборки из .gitignore корня (см. walkFiles). Второй результат
// - способ получения списка: "git" или "walk", третий - число пропущенных
// при обходе файлов каталогов сборки. Ошибка возвращается, если каталог не
// удалось обойти.
func listFiles(root string, useGit bool) ([]string, string, int, error) {
	if useGit {
		if files, err := gitFiles(root); err == nil {
			return files, "git", 0, nil
		}
	}
	files, skipped, err := walkFiles(root)
	if err != nil {
		return nil, "", 0, err
	}
	return files, "walk", skipped, nil
}

// gitFiles запускает git ls-files в каталоге root и оставляет только
// существующие обычные файлы. Ошибка возвращается, если git недоступен или
// root не находится в рабочем дереве git.
func gitFiles(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, rel)
	}
	sort.Strings(files)
	return files, nil
}

// walkFiles обходит каталог root и возвращает пути всех обычных файлов,
// пропуская каталоги и файлы с именем .git, а также каталоги сборки, которые
// никогда не входят в выпуск: node_modules на любой глубине и каталоги из
// шаблонов .gitignore корня вида "имя/" или "/путь/" без подстановочных
// знаков (bin/, web/dist/). Второй результат - число файлов в пропущенных
// каталогах сборки. Ошибка возвращается при сбое чтения каталога.
func walkFiles(root string) ([]string, int, error) {
	ignored := ignoredDirs(root)
	var files []string
	skipped := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() && rel != "." && ignored.match(rel) {
			skipped += countFiles(p)
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	sort.Strings(files)
	return files, skipped, nil
}

// buildDirs - каталоги сборки для обхода: имена на любой глубине и пути
// относительно корня.
type buildDirs struct {
	names map[string]bool
	paths map[string]bool
}

// match сообщает, является ли каталог rel (путь от корня) каталогом сборки.
func (b buildDirs) match(rel string) bool {
	return b.names[path.Base(rel)] || b.paths[rel]
}

// ignoredDirs возвращает каталоги сборки корня root: node_modules и
// каталоги из строк .gitignore корня, оканчивающихся на "/" и не содержащих
// подстановочных знаков и отрицания. Строка без "/" внутри ("dist/") -
// имя на любой глубине, с "/" в начале или внутри ("/bin/", "web/dist/") -
// путь от корня. Нечитаемый .gitignore не добавляет каталогов.
func ignoredDirs(root string) buildDirs {
	b := buildDirs{names: map[string]bool{"node_modules": true}, paths: map[string]bool{}}
	f, err := os.Open(filepath.Join(root, ".gitignore"))
	if err != nil {
		return b
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasSuffix(line, "/") || strings.ContainsAny(line, "*?[!\\#") {
			continue
		}
		name := strings.Trim(line, "/")
		if name == "" {
			continue
		}
		if strings.Contains(strings.TrimSuffix(line, "/"), "/") {
			b.paths[name] = true
		} else {
			b.names[name] = true
		}
	}
	return b
}

// countFiles возвращает число обычных файлов в каталоге dir; ошибки чтения
// не прерывают счёт.
func countFiles(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			n++
		}
		return nil
	})
	return n
}
