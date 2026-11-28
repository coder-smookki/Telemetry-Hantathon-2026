package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// listFiles возвращает отсортированные пути обычных файлов каталога root
// относительно root с разделителем "/". При useGit и root внутри рабочего
// дерева git список берётся из git ls-files: отслеживаемые файлы и
// неотслеживаемые, не попавшие под .gitignore, то есть всё, что уйдёт в
// коммит. Иначе обходится весь каталог, кроме .git. Второй результат -
// способ получения списка: "git" или "walk". Ошибка возвращается, если
// каталог не удалось обойти.
func listFiles(root string, useGit bool) ([]string, string, error) {
	if useGit {
		if files, err := gitFiles(root); err == nil {
			return files, "git", nil
		}
	}
	files, err := walkFiles(root)
	if err != nil {
		return nil, "", err
	}
	return files, "walk", nil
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
// пропуская каталоги и файлы с именем .git. Ошибка возвращается при сбое
// чтения каталога.
func walkFiles(root string) ([]string, error) {
	var files []string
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
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}
